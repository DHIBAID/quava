// Files: send files to a phone, and follow every transfer in either
// direction, with pause, resume and cancel while one is moving.

import { Dialogs, Events } from "@wailsio/runtime";
import { FilesDropped } from "../../bindings/events";
import { DaemonService } from "../../bindings/quava-gui";
import { icon } from "../icons";
import { connectedIds, request, subscribeDevices, type Reply } from "../store";
import {
    dropdown,
    emptyState,
    errorText,
    group,
    h,
    iconButton,
    list,
    renderIfChanged,
    row,
    sentence,
    textButton,
    toast,
    formatSize,
} from "../ui";
import type { Page } from "./page";

type Transfer = {
    id: string;
    peer_device_id: string;
    peer_name?: string;
    direction: "send" | "receive";
    name: string;
    size: number;
    bytes: number;
    rate?: number; // bytes per second
    state: "active" | "done" | "failed" | "cancelled";
    paused: boolean;
    paused_by?: "local" | "peer";
    error?: string;
    path?: string;
};

const POLL_MS = 1000;

export function filesPage(): Page {
    const transfers = list();
    const sendBody = list();
    const clearButton = textButton("Clear finished", () => void clear());
    clearButton.hidden = true;
    let pollTimer: number | undefined;
    let devices: Array<{ id: string; name: string; mountPath: string }> = [];
    const browseBody = list();
    let target = "";

    /* ---- Sending ---------------------------------------------------------- */

    const picker = dropdown("Send to", [], "", (value) => (target = value));

    function renderSend(): void {
        const snapshot = JSON.stringify(devices);
        renderIfChanged(sendBody, snapshot, () => {
            if (!devices.length) {
                return [
                    row(
                        "No phone connected",
                        "Connect a phone on the Devices page to send it files.",
                        null,
                    ),
                ];
            }
            if (!devices.some((d) => d.id === target)) target = devices[0].id;
            picker.setOptions(
                devices.map((d) => ({ value: d.id, label: d.name })),
            );
            picker.value = target;
            const choose = textButton(
                "Choose files…",
                () => void chooseAndSend(),
                "primary",
                "upload",
            );
            return [
                row(
                    devices.length > 1
                        ? "Send to"
                        : `Send to ${devices[0].name}`,
                    "Or drop files anywhere on this page",
                    devices.length > 1
                        ? h("div.q-row-control", {}, picker.element, choose)
                        : choose,
                ),
            ];
        });
    }

    async function chooseAndSend(): Promise<void> {
        // Fix the recipient before the chooser opens: while it is open the
        // device list can refresh and move `target` to another phone.
        const recipient = target;
        let chosen: string[] | string;
        try {
            chosen = await Dialogs.OpenFile({
                Title: "Send files",
                CanChooseFiles: true,
                AllowsMultipleSelection: true,
            });
        } catch (error) {
            toast(errorText(error));
            return;
        }
        const paths = (Array.isArray(chosen) ? chosen : [chosen]).filter(
            Boolean,
        );
        if (!paths.length) return;
        if (recipient && !devices.some((d) => d.id === recipient)) {
            toast("That phone disconnected, so nothing was sent");
            return;
        }
        await send(paths, recipient);
    }

    /** Sends files to a phone, one after another (the daemon queues them). */
    async function send(paths: string[], recipient: string): Promise<void> {
        if (!paths.length) return;
        if (!recipient) {
            toast("Connect a phone first to send it files");
            return;
        }
        try {
            await request("file-push", { peer_device_id: recipient, paths });
            toast(
                paths.length === 1
                    ? "Sending…"
                    : `Sending ${paths.length} files…`,
            );
        } catch (error) {
            toast(errorText(error));
        }
        poll();
    }

    subscribeDevices((reply) => {
        const connected = connectedIds(reply);
        const all: Reply[] = Array.isArray(reply?.devices)
            ? reply!.devices
            : [];
        const settings: Reply = reply?.device_settings ?? {};
        devices = all
            .filter((d) => connected.has(d.peer_device_id))
            .map((d) => ({
                id: String(d.peer_device_id),
                name:
                    typeof d.peer_device_name === "string" && d.peer_device_name
                        ? d.peer_device_name
                        : "Your phone",
                mountPath:
                    typeof settings[d.peer_device_id]?.mount_path === "string"
                        ? settings[d.peer_device_id].mount_path
                        : "",
            }));
        renderSend();
        renderBrowse();
    });

    /* ---- Browsing the phone ------------------------------------------------ */

    // quavad mounts the folders a phone shares while it is connected; this
    // only shows where, and opens it.
    function renderBrowse(): void {
        renderIfChanged(browseBody, JSON.stringify(devices), () => {
            if (!devices.length)
                return [
                    row(
                        "No phone connected",
                        "Connect a phone to browse its folders.",
                        null,
                    ),
                ];
            return devices.map((d) =>
                d.mountPath
                    ? row(
                          `Browse ${d.name}`,
                          d.mountPath,
                          textButton(
                              "Open",
                              () =>
                                  DaemonService.OpenPath(d.mountPath).catch(
                                      (error) => toast(errorText(error)),
                                  ),
                              "",
                              "folder",
                          ),
                      )
                    : row(
                          `Browse ${d.name}`,
                          "Nothing shared yet. On the phone, open Quava's settings, then Files, and share a folder.",
                          null,
                      ),
            );
        });
    }

    /* ---- Transfers -------------------------------------------------------- */

    async function act(command: string, transfer: Transfer): Promise<void> {
        try {
            await request(command, { transfer_id: transfer.id });
        } catch (error) {
            toast(errorText(error));
        }
        poll();
    }

    async function clear(): Promise<void> {
        try {
            await request("file-transfers-clear");
        } catch (error) {
            toast(errorText(error));
        }
        poll();
    }

    function describe(t: Transfer): string {
        const sending = t.direction === "send";
        const peer = t.peer_name || "your phone";
        const progress = `${formatSize(t.bytes)} of ${formatSize(t.size)}`;
        const speed = t.rate && t.rate > 0 ? ` · ${formatSize(t.rate)}/s` : "";
        switch (t.state) {
            case "active":
                if (t.paused)
                    return t.paused_by === "peer"
                        ? `Paused on ${peer} · ${progress}`
                        : `Paused · ${progress}`;
                return `${sending ? `Sending to ${peer}` : `Receiving from ${peer}`} · ${progress}${speed}`;
            case "done":
                return `${sending ? `Sent to ${peer}` : `Received from ${peer}`} · ${formatSize(t.size)}${speed ? `${speed} average` : ""}`;
            case "cancelled":
                return sentence(t.error || "Cancelled");
            default:
                return sentence(t.error || "Failed");
        }
    }

    function transferRow(t: Transfer): HTMLElement {
        const failed = t.state === "failed" || t.state === "cancelled";
        const fraction = t.size > 0 ? Math.min(1, t.bytes / t.size) : 0;

        const controls: HTMLElement[] = [];
        if (t.state === "active") {
            controls.push(
                t.paused
                    ? iconButton(
                          "play",
                          "Resume",
                          () => void act("file-transfer-resume", t),
                      )
                    : iconButton(
                          "pause",
                          "Pause",
                          () => void act("file-transfer-pause", t),
                      ),
                iconButton(
                    "close",
                    "Cancel",
                    () => void act("file-transfer-cancel", t),
                ),
            );
        } else if (t.state === "done" && t.direction === "receive" && t.path) {
            controls.push(
                textButton("Open", () =>
                    DaemonService.OpenPath(t.path!).catch((error) =>
                        toast(errorText(error)),
                    ),
                ),
            );
        }
        // Rows are rebuilt on every progress change; these keys let poll()
        // put keyboard focus back on the same control afterwards.
        controls.forEach(
            (control, i) => (control.dataset.focusKey = `${t.id}:${i}`),
        );

        return h(
            "div.q-list-row.q-transfer",
            {},
            h(
                "span.q-transfer-icon",
                {},
                failed
                    ? (() => {
                          const i = icon("error", 22);
                          i.classList.add("failed");
                          return i;
                      })()
                    : icon(t.direction === "send" ? "upload" : "download", 22),
            ),
            h(
                "div.q-row-text",
                {},
                h(
                    "div.q-row-title.q-ellipsis",
                    { title: t.path ?? t.name },
                    t.name,
                ),
                h("div.q-dim", { class: failed ? "failed" : "" }, describe(t)),
                t.state === "active"
                    ? h(
                          "div.q-transfer-bar",
                          { class: t.paused ? "paused" : "" },
                          h("div", {
                              style: `width: ${(fraction * 100).toFixed(1)}%`,
                          }),
                      )
                    : null,
            ),
            controls.length ? h("div.q-row-control", {}, ...controls) : null,
        );
    }

    function poll(): void {
        request("file-transfers")
            .then((reply) => {
                const items: Transfer[] = Array.isArray(reply.transfers)
                    ? reply.transfers.filter(Boolean)
                    : [];
                clearButton.hidden = !items.some((t) => t.state !== "active");
                const focused = document.activeElement;
                const focusKey =
                    focused instanceof HTMLElement &&
                    transfers.contains(focused)
                        ? focused.dataset.focusKey
                        : undefined;
                renderIfChanged(transfers, JSON.stringify(items), () =>
                    items.length
                        ? items.map(transferRow)
                        : [
                              emptyState(
                                  "folder",
                                  "No transfers yet",
                                  "Files you send, and files your phone sends here, show up here.",
                              ),
                          ],
                );
                if (focusKey && !transfers.contains(document.activeElement)) {
                    transfers
                        .querySelector<HTMLElement>(
                            `[data-focus-key="${CSS.escape(focusKey)}"]`,
                        )
                        ?.focus();
                }
            })
            .catch((error) => {
                renderIfChanged(transfers, `error:${errorText(error)}`, () => [
                    emptyState(
                        "folder",
                        "Can't list transfers",
                        errorText(error),
                    ),
                ]);
            });
    }

    // Files dragged from a file manager anywhere onto this page are sent to
    // the chosen phone. The window takes the drop natively (the webview would
    // only see the files' contents, not their paths) and main.go forwards it.
    Events.On(FilesDropped, (event) => {
        const paths = Array.isArray(event.data)
            ? event.data.filter(
                  (p: unknown): p is string => typeof p === "string",
              )
            : [];
        void send(paths, target);
    });

    const root = h(
        "section.q-page.q-drop-page",
        { "data-file-drop-target": true },
        group("Send files", null, null, sendBody),
        group(
            "Phone folders",
            "Folders your phone shares, mounted here like a drive.",
            null,
            browseBody,
        ),
        group("Transfers", null, clearButton, transfers),
    );
    renderSend();
    renderBrowse();

    return {
        root,
        shown: () => {
            poll();
            if (pollTimer === undefined)
                pollTimer = window.setInterval(poll, POLL_MS);
        },
        hidden: () => {
            window.clearInterval(pollTimer);
            pollTimer = undefined;
        },
    };
}
