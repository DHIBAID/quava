// Settings, grouped by feature: connection, notifications, clipboard, remote
// input, SSH, files, find my phone and the device itself. Most options belong to one
// phone and come with the shared device list; notification filters and the
// folders section apply to every phone and are fetched separately.

import { Dialogs } from "@wailsio/runtime";
import { icon, type IconKind } from "../icons";
import {
    connectedIds,
    refreshDevices,
    request,
    subscribeDevices,
    type Reply,
} from "../store";
import {
    blockRow,
    dropdown,
    confirmDialog,
    emptyState,
    errorText,
    group,
    h,
    list,
    renderIfChanged,
    row,
    sentence,
    textButton,
    toast,
    toggle,
} from "../ui";
import type { Page } from "./page";

/* ---- Option tables ------------------------------------------------------- */

const SYNC_OPTIONS: Array<{ value: string; command: string; label: string }> = [
    {
        value: "toHost",
        command: "notif-sync-tohost",
        label: "Phone to computer",
    },
    { value: "both", command: "notif-sync-both", label: "Both ways" },
    {
        value: "toClient",
        command: "notif-sync-toclient",
        label: "Computer to phone",
    },
    { value: "none", command: "notif-sync-stop", label: "Off" },
];

const SILENT_OPTIONS: Array<{ value: string; label: string }> = [
    { value: "preserve", label: "Show without sound" },
    { value: "normal", label: "Show like any other" },
    { value: "drop", label: "Don't show" },
];

/** Android Notification.category values worth muting, with friendly names. */
const CATEGORIES: Array<{ value: string; label: string }> = [
    { value: "promo", label: "Promotions" },
    { value: "social", label: "Social" },
    { value: "recommendation", label: "Suggestions" },
    { value: "msg", label: "Messages" },
    { value: "email", label: "Email" },
    { value: "event", label: "Calendar" },
    { value: "reminder", label: "Reminders" },
    { value: "progress", label: "Progress" },
    { value: "transport", label: "Media playback" },
    { value: "service", label: "Background services" },
    { value: "status", label: "Status" },
    { value: "sys", label: "System" },
];

/* ---- Building blocks ----------------------------------------------------- */

function flag(
    settings: Reply | undefined,
    name: string,
    fallback: boolean,
): boolean {
    return settings && typeof settings[name] === "boolean"
        ? settings[name]
        : fallback;
}

/** One group of settings: a heading over a boxed list of rows. */
function section(
    title: string,
    description: string | null,
    ...rows: Array<Node | null>
): HTMLElement {
    return group(title, description, null, list(...rows));
}

/** A switch that flips back if the daemon refuses the change. */
function settingToggle(
    label: string,
    checked: boolean,
    commands: [on: string, off: string],
    messages: [on: string, off: string],
    send: (command: string, success: string) => Promise<boolean>,
): HTMLLabelElement {
    const control = toggle(
        checked,
        async (on) => {
            const ok = await send(
                on ? commands[0] : commands[1],
                on ? messages[0] : messages[1],
            );
            if (!ok) control.querySelector("input")!.checked = !on;
        },
        label,
    );
    return control;
}

/* ---- Notification filters (shared by every phone) ------------------------ */

type Filters = {
    MutedApps: string[];
    OnlyApps: string[];
    MutedCategories: string[];
    Silent: string;
};

function readFilters(raw: Reply | undefined): Filters {
    const list = (value: unknown): string[] =>
        Array.isArray(value)
            ? value.filter((v): v is string => typeof v === "string")
            : [];
    // Go encodes these fields under their struct names.
    return {
        MutedApps: list(raw?.MutedApps ?? raw?.muted_apps),
        OnlyApps: list(raw?.OnlyApps ?? raw?.only_apps),
        MutedCategories: list(raw?.MutedCategories ?? raw?.muted_categories),
        Silent: String(raw?.Silent ?? raw?.silent ?? "") || "preserve",
    };
}

const fold = (a: string, b: string) => a.toLowerCase() === b.toLowerCase();

/**
 * The filter controls. Built once and moved into whichever Notifications card
 * is showing, so typing in a field survives device-list refreshes.
 */
function filtersBlock(): { element: HTMLElement; load: () => void } {
    let filters: Filters = readFilters(undefined);
    let saving: Promise<void> = Promise.resolve();

    const silent = dropdown(
        "Silent notifications",
        SILENT_OPTIONS,
        "preserve",
        (value) => save({ ...filters, Silent: value }),
    );
    const categories = h("div.q-chip-row", {
        role: "group",
        "aria-label": "Muted categories",
    });
    const muted = tagEditor("App name, e.g. Instagram", (list) =>
        save({ ...filters, MutedApps: list }),
    );
    const only = tagEditor("App name, e.g. WhatsApp", (list) =>
        save({ ...filters, OnlyApps: list }),
    );
    const status = h("div.q-dim.q-filter-status", {});

    function render(): void {
        silent.value = filters.Silent;
        categories.replaceChildren(
            ...CATEGORIES.map((c) => {
                const on = filters.MutedCategories.some((m) =>
                    fold(m, c.value),
                );
                return h(
                    "button.q-filter-chip",
                    {
                        class: on ? "on" : "",
                        "aria-pressed": String(on),
                        title: on
                            ? `Show ${c.label.toLowerCase()} again`
                            : `Hide ${c.label.toLowerCase()}`,
                        onclick: () =>
                            save({
                                ...filters,
                                MutedCategories: on
                                    ? filters.MutedCategories.filter(
                                          (m) => !fold(m, c.value),
                                      )
                                    : [...filters.MutedCategories, c.value],
                            }),
                    },
                    on ? icon("close", 14) : null,
                    c.label,
                );
            }),
        );
        muted.set(filters.MutedApps);
        only.set(filters.OnlyApps);
        status.textContent = filters.OnlyApps.length
            ? `Only ${filters.OnlyApps.join(", ")} will show on this computer.`
            : "";
    }

    function save(next: Filters): void {
        // One write at a time, each from the state the last one left.
        saving = saving.then(async () => {
            try {
                const reply = await request("notif-filters-set", {
                    filters: next,
                });
                filters = readFilters(reply.filters ?? next);
            } catch (error) {
                toast(sentence(errorText(error)));
            }
            render();
        });
    }

    function load(): void {
        request("notif-filters-get")
            .then((reply) => {
                filters = readFilters(reply.filters);
                render();
            })
            .catch(() => undefined);
    }

    render();
    const element = section(
        "Notification filters",
        "Apply to every phone",
        row("Silent notifications", null, silent.element),
        blockRow(
            "Hide categories",
            null,
            categories,
        ),
        blockRow(
            "Hide apps",
            null,
            muted.element,
        ),
        blockRow(
            "Show only these apps",
            "When set, every other app is hidden",
            only.element,
            status,
        ),
    );
    return { element, load };
}

/** A list of removable names with a field to add more. */
function tagEditor(
    placeholder: string,
    onChange: (list: string[]) => void,
): { element: HTMLElement; set: (list: string[]) => void } {
    let items: string[] = [];
    const tags = h("div.q-chip-row", {});
    const input = h("input.q-field", {
        type: "text",
        placeholder,
        spellcheck: "false",
    });
    const add = textButton("Add", () => commit());

    function commit(): void {
        const value = input.value.trim();
        if (!value) return;
        input.value = "";
        if (items.some((item) => fold(item, value))) return;
        onChange([...items, value]);
    }

    input.addEventListener("keydown", (event) => {
        if (event.key === "Enter") commit();
    });

    function set(list: string[]): void {
        items = list;
        tags.hidden = list.length === 0;
        tags.replaceChildren(
            ...list.map((item) =>
                h(
                    "span.q-tag",
                    {},
                    item,
                    h(
                        "button.q-tag-remove",
                        {
                            title: `Remove ${item}`,
                            "aria-label": `Remove ${item}`,
                            onclick: () =>
                                onChange(items.filter((i) => i !== item)),
                        },
                        icon("close", 12),
                    ),
                ),
            ),
        );
    }

    return {
        element: h(
            "div.q-tag-editor",
            {},
            tags,
            h("div.q-inline", {}, input, add),
        ),
        set,
    };
}

/* ---- Per-phone sections -------------------------------------------------- */

function phoneSections(
    device: Reply,
    settings: Reply | undefined,
    connected: boolean,
    filters: HTMLElement,
): HTMLElement[] {
    const id: string = device.peer_device_id;
    const name: string =
        typeof device.peer_device_name === "string"
            ? device.peer_device_name
            : "Unnamed device";

    /** Runs a per-phone command; true if the daemon accepted it. */
    async function send(command: string, success: string): Promise<boolean> {
        let ok = true;
        try {
            await request(command, { peer_device_id: id });
            toast(success);
        } catch (error) {
            toast(sentence(errorText(error)));
            ok = false;
        }
        void refreshDevices();
        return ok;
    }

    const needsConnection = (button: HTMLButtonElement) => {
        button.disabled = !connected;
        if (!connected) button.title = "Connect the phone first";
        return button;
    };

    const actionButton = (
        label: string,
        kind: IconKind,
        command: string,
        success: string,
    ) =>
        needsConnection(
            textButton(label, () => void send(command, success), "", kind),
        );

    const connection = section(
        "Connection",
        null,
        row(
            "Connect automatically",
            "Whenever the phone is on the same network",
            settingToggle(
                "Connect automatically",
                flag(settings, "auto_connect", true),
                ["autoconnect-on", "autoconnect-off"],
                ["Will connect automatically", "Won't connect automatically"],
                send,
            ),
        ),
    );

    const sync = dropdown(
        "Notification sync direction",
        SYNC_OPTIONS,
        typeof settings?.notification_sync === "string"
            ? settings.notification_sync
            : "toHost",
        (value) => {
            const option = SYNC_OPTIONS.find((o) => o.value === value);
            if (option) void send(option.command, "Notification sync updated");
        },
    );
    const notifications = section(
        "Notifications",
        null,
        row("Mirror notifications", null, sync.element),
    );

    const clipboard = section(
        "Clipboard",
        null,
        row(
            "Share clipboard automatically",
            "Copy on one device, paste on the other",
            settingToggle(
                "Sync clipboard automatically",
                flag(settings, "clipboard_sync", false),
                ["clipboard-sync-on", "clipboard-sync-off"],
                ["Clipboard sync is on", "Clipboard sync is off"],
                send,
            ),
        ),
        row(
            "Send this computer's clipboard",
            null,
            actionButton(
                "Send",
                "clipboard",
                "clipboard-push",
                "Clipboard sent to your phone",
            ),
        ),
    );

    const input = section(
        "Remote input",
        "Use the phone as a touchpad and keyboard",
        row(
            "Allow remote input",
            null,
            settingToggle(
                "Allow remote input",
                flag(settings, "input_enabled", false),
                ["input-enable", "input-disable"],
                ["Your phone can control this computer", "Remote input is off"],
                send,
            ),
        ),
        row(
            "Turn on whenever the phone connects",
            null,
            settingToggle(
                "Allow remote input on every connection",
                flag(settings, "input_auto", false),
                ["input-auto-on", "input-auto-off"],
                [
                    "Remote input will turn on whenever this phone connects",
                    "Remote input will need turning on each time",
                ],
                send,
            ),
        ),
    );

    const ssh = section(
        "SSH",
        null,
        row(
            "Allow a terminal from the phone",
            "Runs over Quava's encrypted link. No SSH server or open port needed.",
            settingToggle(
                "Allow SSH",
                flag(settings, "ssh_allowed", false),
                ["ssh-enable", "ssh-disable"],
                [
                    "This phone can open a terminal here",
                    "SSH is off for this phone",
                ],
                send,
            ),
        ),
    );

    const files = section(
        "Files",
        null,
        row(
            "Accept files from the phone",
            "Saved to the Quava folder in your home directory. Otherwise the phone's files are declined.",
            settingToggle(
                "Accept files",
                flag(settings, "auto_accept_ft", false),
                ["ft-auto-accept-on", "ft-auto-accept-off"],
                [
                    "Files from this phone will be saved",
                    "Files from this phone will be declined",
                ],
                send,
            ),
        ),
        row(
            "Let the phone browse this computer",
            "Its file explorer can open, download, upload, rename and delete your files.",
            settingToggle(
                "Allow browsing",
                flag(settings, "browse_allowed", false),
                ["browse-enable", "browse-disable"],
                [
                    "This phone can browse this computer",
                    "Browsing is off for this phone",
                ],
                send,
            ),
        ),
    );

    const find = section(
        "Find my phone",
        null,
        row(
            "Ping",
            "Shows a notification on the phone",
            actionButton("Ping", "ping", "ping", "Ping sent"),
        ),
        row(
            "Ring",
            "Plays a loud sound, even on silent",
            actionButton(
                "Ring",
                "bell",
                "ring",
                "Your phone should be ringing",
            ),
        ),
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
            if (confirmed) void send("unpair", "Device unpaired");
        },
        "danger",
    );
    const paired =
        typeof device.paired_at === "string" &&
        !Number.isNaN(Date.parse(device.paired_at))
            ? `Paired ${new Date(device.paired_at).toLocaleDateString(undefined, { dateStyle: "medium" })}`
            : "Paired";
    const deviceCard = section(
        "Device",
        `${name} · ${paired}`,
        row("Unpair", "Both devices forget each other", unpair),
    );

    return [
        connection,
        notifications,
        filters,
        clipboard,
        input,
        ssh,
        files,
        find,
        deviceCard,
    ];
}

/* ---- Page ---------------------------------------------------------------- */

/**
 * Folders this computer uses for every phone: where files from phones are
 * saved, and where phones' shared folders are mounted. Not per phone, so
 * they sit below the phone's own settings.
 */
function foldersBlock(): { element: HTMLElement; load: () => void } {
    const body = list();
    const folders = { save: "", mount: "" };

    function render(): void {
        renderIfChanged(body, JSON.stringify(folders), () => [
            row(
                "Save files from your phone to",
                folders.save || "…",
                textButton("Change…", () => void choose("save")),
            ),
            row(
                "Mount phones' shared folders in",
                folders.mount ? `${folders.mount} (one folder per phone)` : "…",
                textButton("Change…", () => void choose("mount")),
            ),
        ]);
    }

    async function load(): Promise<void> {
        const [save, mount] = await Promise.allSettled([
            request("file-transfer-dir"),
            request("file-transfer-mount-dir"),
        ]);
        folders.save =
            save.status === "fulfilled"
                ? String(save.value.directory ?? "")
                : "";
        folders.mount =
            mount.status === "fulfilled"
                ? String(mount.value.directory ?? "")
                : "";
        render();
    }

    async function choose(which: "save" | "mount"): Promise<void> {
        const title =
            which === "save"
                ? "Save files from your phone to"
                : "Mount phones' shared folders in";
        let chosen: string;
        try {
            chosen = await Dialogs.OpenFile({
                Title: title,
                CanChooseDirectories: true,
                CanChooseFiles: false,
                CanCreateDirectories: true,
                Directory: folders[which] || undefined,
                ButtonText: "Choose",
            });
        } catch (error) {
            toast(errorText(error));
            return;
        }
        if (!chosen) return;
        try {
            const reply = await request(
                which === "save"
                    ? "file-transfer-dir-set"
                    : "file-transfer-mount-dir-set",
                { path: chosen },
            );
            folders[which] =
                typeof reply.directory === "string" ? reply.directory : chosen;
            render();
            toast(
                which === "save"
                    ? `Files from your phone will be saved to ${folders.save}`
                    : `Phones will be mounted in ${folders.mount}`,
            );
        } catch (error) {
            // e.g. a folder in /mnt this user doesn't own; the daemon's
            // message says how to hand it over.
            toast(errorText(error));
        }
    }

    render();
    return {
        element: group("Folders", "For every phone", null, body),
        load: () => void load(),
    };
}

export function settingsPage(): Page {
    const folders = foldersBlock();
    const filters = filtersBlock();
    let pickerKey = "";
    const phonePicker = dropdown("Phone", [], "", (value) => {
        selected = value;
        snapshot = "";
        render(lastReply);
    });
    // Only shown when there is more than one phone to choose from.
    const pickerRow = list(row("Phone", null, phonePicker.element));
    pickerRow.hidden = true;

    const sections = h("div.q-groups", {});
    let selected: string | null = null;
    let snapshot = "";
    let lastReply: Reply | null = null;

    function render(reply: Reply | null): void {
        lastReply = reply;
        const devices: Reply[] = Array.isArray(reply?.devices)
            ? reply!.devices.filter(
                  (d: Reply) => typeof d?.peer_device_id === "string",
              )
            : [];

        if (devices.length === 0) {
            selected = null;
            pickerRow.hidden = true;
            const key = reply === null ? "none:daemon" : "none:paired";
            if (snapshot !== key) {
                snapshot = key;
                sections.replaceChildren(
                    emptyState(
                        "settings",
                        "No paired devices",
                        reply === null
                            ? "The Quava daemon isn't running."
                            : "Pair a phone from the Devices page first.",
                    ),
                );
            }
            return;
        }

        if (!selected || !devices.some((d) => d.peer_device_id === selected)) {
            selected = devices[0].peer_device_id;
        }

        // A picker only when there is more than one phone to choose from.
        const key = JSON.stringify(
            devices.map((d) => [d.peer_device_id, d.peer_device_name]),
        );
        if (pickerKey !== key) {
            pickerKey = key;
            phonePicker.setOptions(
                devices.map((d) => ({
                    value: d.peer_device_id,
                    label: d.peer_device_name || "Unnamed device",
                })),
            );
        }
        phonePicker.value = selected!;
        pickerRow.hidden = devices.length < 2;

        const device = devices.find((d) => d.peer_device_id === selected)!;
        const settings: Reply | undefined = reply?.device_settings?.[selected!];
        const connected = connectedIds(reply).has(selected!);

        // Battery and signal change every few seconds and are left out, so an
        // open dropdown isn't rebuilt (and closed) under the pointer.
        const next = JSON.stringify([
            selected,
            connected,
            device,
            settings ?? null,
        ]);
        if (next === snapshot) return;
        snapshot = next;
        sections.replaceChildren(
            ...phoneSections(device, settings, connected, filters.element),
        );
    }

    subscribeDevices(render);

    return {
        root: h("section.q-page", {}, pickerRow, sections, folders.element),
        shown: () => {
            filters.load();
            folders.load();
        },
    };
}
