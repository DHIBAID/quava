// Devices: paired phones with their live status, and pairing new ones.

import { DaemonService } from "../../bindings/quava-gui";
import { icon } from "../icons";
import {
    connectedIds,
    deviceAction,
    refreshDevices,
    request,
    subscribeDevices,
    type Reply,
} from "../store";
import {
    chip,
    confirmDialog,
    emptyState,
    errorText,
    formatSize,
    group,
    h,
    list,
    renderIfChanged,
    textButton,
    toast,
} from "../ui";
import type { Page } from "./page";

function shortId(id: string): string {
    return id.length > 12 ? `${id.slice(0, 6)}…${id.slice(-4)}` : id;
}

function str(
    object: Reply | null | undefined,
    name: string,
    fallback = "",
): string {
    const value = object?.[name];
    return typeof value === "string" ? value : fallback;
}

function num(
    object: Reply | null | undefined,
    name: string,
    fallback = -1,
): number {
    const value = object?.[name];
    return typeof value === "number" ? value : fallback;
}

/* ---- Phone status pills ------------------------------------------------------ */

const LEVEL_WORDS = ["Very weak", "Weak", "Fair", "Good", "Excellent"];

function pill(content: Node[], text: string, variant = ""): HTMLElement {
    return h(
        "span.q-stat",
        { class: variant },
        ...content,
        h("span", {}, text),
    );
}

function batteryPill(status: Reply): HTMLElement {
    const percent = num(status, "battery_percent");
    const state = str(status, "battery_state", "unknown");
    const charging = state === "charging";
    const full = state === "full";

    const icons: Node[] = [icon("battery", 22, percent)];
    if (charging) icons.push(icon("bolt", 14));

    let text = `${percent}%`;
    if (percent < 0) text = "Battery unknown";
    else if (charging) text = `${percent}% · charging`;
    else if (full) text = `${percent}% · full`;

    const variant =
        charging || full ? "good" : percent >= 0 && percent <= 15 ? "low" : "";
    return pill(icons, text, variant);
}

function networkPills(status: Reply): HTMLElement[] {
    if (status.airplane === true) return [pill([], "Airplane mode", "muted")];

    const pills: HTMLElement[] = [];
    const network = str(status, "network", "none");
    const generation = str(status, "cell_generation");
    const wifiLevel = num(status, "wifi_level");
    const cellLevel = num(status, "cell_level");

    if (network === "wifi") {
        pills.push(
            pill(
                [icon("wifi", 20, wifiLevel)],
                wifiLevel >= 0
                    ? `Wi-Fi · ${LEVEL_WORDS[wifiLevel] ?? ""}`
                    : "Wi-Fi",
            ),
        );
    } else if (network === "ethernet") {
        pills.push(pill([], "Ethernet"));
    } else if (network === "none") {
        pills.push(pill([], "No network", "muted"));
    }

    // The mobile radio is worth showing even while Wi-Fi carries the traffic.
    if (cellLevel >= 0 || generation) {
        pills.push(
            pill([icon("signal", 20, cellLevel)], generation || "Mobile"),
        );
    }
    return pills;
}

function statusStrip(status: Reply): HTMLElement {
    const strip = h(
        "div.q-stats",
        {},
        batteryPill(status),
        ...networkPills(status),
    );

    const bluetooth = status.bluetooth === true;
    strip.append(
        pill(
            [icon("bluetooth", 18)],
            bluetooth ? "On" : "Off",
            bluetooth ? "" : "muted",
        ),
    );

    const free = num(status, "storage_free");
    if (free >= 0 && num(status, "storage_total") > 0)
        strip.append(pill([], `${formatSize(free)} free`));

    return strip;
}

/* ---- Paired device card ------------------------------------------------------ */

function deviceCard(
    device: Reply,
    status: Reply | undefined,
    connected: boolean,
): HTMLElement {
    const id = str(device, "peer_device_id");
    const name = str(device, "peer_device_name", "Unnamed device");

    const model = str(status, "model");
    const version = str(status, "android_version");
    // Phones often report their model as their name; don't say it twice.
    const details = [
        model && model !== name ? model : "",
        version ? `Android ${version}` : "",
    ].filter(Boolean);
    const meta = details.length
        ? h("span.q-dim.q-ellipsis", {}, details.join(" · "))
        : model
          ? null
          : h("span.q-mono", {}, shortId(id));

    const connect = textButton(
        connected ? "Disconnect" : "Connect",
        () =>
            void deviceAction(
                connected ? "disconnect" : "connect",
                id,
                connected ? "Disconnected" : "Connecting…",
            ),
        connected ? "" : "primary",
    );

    const unpair = textButton(
        "Unpair",
        async () => {
            const confirmed = await confirmDialog({
                title: `Unpair ${name}?`,
                detail: "This computer and the phone will both forget each other. You'll need to pair again to reconnect.",
                confirm: "Unpair",
                danger: true,
            });
            if (confirmed) void deviceAction("unpair", id, "Device unpaired");
        },
        "danger",
    );
    unpair.classList.add("flat");

    const card = list(
        h(
            "div.q-list-row.q-device-top",
            {},
            h("div.q-avatar", {}, icon("phone", 22)),
            h(
                "div.q-device-text",
                {},
                h("div.q-title.q-ellipsis", {}, name),
                h(
                    "div.q-device-meta",
                    {},
                    chip(connected ? "Connected" : "Offline", connected),
                    meta,
                ),
            ),
            h("div.q-row-control", {}, unpair, connect),
        ),
    );
    card.classList.add("q-device");
    card.classList.toggle("connected", connected);

    if (connected) {
        card.append(
            h(
                "div.q-list-row",
                {},
                status
                    ? statusStrip(status)
                    : h(
                          "div.q-dim",
                          {},
                          "Waiting for the phone to report its status…",
                      ),
            ),
        );
    }
    return card;
}

/* ---- Page ----------------------------------------------------------------------- */

export function devicesPage(): Page {
    const pairedBox = h("div.q-stack", {});
    const nearbyBox = list(
        h(
            "div.q-list-row",
            {},
            h(
                "div.q-dim",
                {},
                "Open Quava on the phone, then search this network for it.",
            ),
        ),
    );
    let pairedIds = new Set<string>();

    subscribeDevices((reply) => {
        if (!reply) {
            pairedIds = new Set();
            renderIfChanged(pairedBox, "offline", () => [
                list(
                    emptyState(
                        "phone",
                        "Can't reach the Quava daemon",
                        "Start it with: systemctl --user start quavad",
                    ),
                ),
            ]);
            return;
        }

        // Rebuild only when something changed, so nothing flickers under the pointer.
        renderIfChanged(pairedBox, JSON.stringify(reply), () => {
            const connected = connectedIds(reply);
            const statuses: Reply = reply.device_status ?? {};
            const devices: Reply[] = Array.isArray(reply.devices)
                ? reply.devices
                : [];
            const cards = devices
                .filter((device) => typeof device?.peer_device_id === "string")
                .map((device) =>
                    deviceCard(
                        device,
                        statuses[device.peer_device_id],
                        connected.has(device.peer_device_id),
                    ),
                );

            pairedIds = new Set(
                devices.map((device) => device?.peer_device_id).filter(Boolean),
            );
            return cards.length
                ? cards
                : [
                      list(
                          emptyState(
                              "phone",
                              "No paired devices yet",
                              "Open Quava on your phone, then search for it below.",
                          ),
                      ),
                  ];
        });
    });

    const findButton = textButton("Search", () => void find(), "", "search");

    async function find(): Promise<void> {
        findButton.disabled = true;
        nearbyBox.replaceChildren(
            h(
                "div.q-searching",
                {},
                h("span.q-spinner", {}),
                h("span.q-body", {}, "Looking on your network…"),
            ),
        );
        try {
            const reply = await request("discover", { timeout_ms: 8000 });
            const found: Reply[] = Array.isArray(reply.discovered)
                ? reply.discovered.filter(Boolean)
                : [];
            nearbyBox.replaceChildren(
                ...(found.length
                    ? found.map(nearbyRow)
                    : [
                          emptyState(
                              "search",
                              "Nothing found",
                              "Make sure Quava is open on your phone and both are on the same network.",
                          ),
                      ]),
            );
        } catch (error) {
            nearbyBox.replaceChildren(
                emptyState("search", "Search failed", errorText(error)),
            );
        } finally {
            findButton.disabled = false;
        }
    }

    function nearbyRow(device: Reply): HTMLElement {
        const id = str(device, "peer_device_id", str(device, "PeerDeviceID"));
        const name = str(device, "Name", str(device, "name", "Unnamed device"));
        const address = str(device, "Address");

        let action: HTMLElement | null = null;
        if (pairedIds.has(id)) action = chip("Already paired", false);
        else if (id)
            action = textButton("Pair", () => void pair(id, name), "primary");

        return h(
            "div.q-list-row",
            {},
            h(
                "div.q-row-text",
                {},
                h("div.q-row-title", {}, name),
                h("div.q-mono", {}, address || id),
            ),
            action,
        );
    }

    const root = h(
        "section.q-page",
        {},
        pairedBox,
        group("Add a phone", null, findButton, nearbyBox),
    );

    return { root, shown: () => void refreshDevices() };
}

/** Pairing: the daemon asks the phone, both show a code, the user compares them. */
async function pair(peerDeviceId: string, name: string): Promise<void> {
    toast("Waiting for the phone to show a pairing code…");
    try {
        const code = await DaemonService.PairStart(peerDeviceId);
        if (!code.paired) {
            const peer = code.peerName || name || "this device";
            const accepted = await confirmDialog({
                title: `Pair with ${peer}?`,
                detail: `Check that this code matches the one on ${peer}:`,
                code: code.code,
                confirm: "Pair",
            });
            await DaemonService.PairFinish(accepted);
            if (!accepted) {
                toast("Pairing cancelled");
                return;
            }
        }
        toast("Paired. You can connect now.");
        void refreshDevices();
    } catch (error) {
        toast(errorText(error));
    }
}
