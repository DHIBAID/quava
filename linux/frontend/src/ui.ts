// Small DOM helpers and the app-wide widgets (toast, busy bar, dialogs).

import { icon, type IconKind } from "./icons";

type Child = Node | string | null | undefined | false;
type Attrs = Record<
    string,
    string | number | boolean | EventListener | undefined | null
>;

/** Creates an element: h("div.q-card.connected", {title: "x"}, child, ...). */
export function h<K extends keyof HTMLElementTagNameMap>(
    spec: K | `${K}.${string}`,
    attrs: Attrs = {},
    ...children: Child[]
): HTMLElementTagNameMap[K] {
    const [tag, ...classes] = spec.split(".");
    const element = document.createElement(tag as K);
    if (classes.length) element.className = classes.join(" ");

    for (const [name, value] of Object.entries(attrs)) {
        if (value === undefined || value === null || value === false) continue;
        if (name.startsWith("on") && typeof value === "function") {
            element.addEventListener(name.slice(2), value as EventListener);
        } else if (name === "class") {
            element.classList.add(...String(value).split(" ").filter(Boolean));
        } else if (value === true) {
            element.setAttribute(name, "");
        } else {
            element.setAttribute(name, String(value));
        }
    }

    for (const child of children) {
        if (child === null || child === undefined || child === false) continue;
        element.append(child);
    }
    return element;
}

export function iconButton(
    kind: IconKind,
    tooltip: string,
    onClick: () => void,
    extraClass = "",
): HTMLButtonElement {
    return h(
        "button.q-icon-button",
        {
            title: tooltip,
            "aria-label": tooltip,
            class: extraClass,
            onclick: onClick,
        },
        icon(kind, 20),
    );
}

export function textButton(
    label: string,
    onClick: () => void,
    variant: "" | "primary" | "danger" = "",
    kind?: IconKind,
): HTMLButtonElement {
    return h(
        "button.q-button",
        { class: variant, onclick: onClick },
        kind ? icon(kind, 16) : null,
        h("span", {}, label),
    );
}

/**
 * A titled group of rows, the basic layout unit of every page: a heading
 * with an optional description and action, then a body (usually a list()).
 */
export function group(
    title: string,
    description: string | null,
    action: Node | null,
    body: Node,
): HTMLElement {
    return h(
        "section.q-group",
        {},
        h(
            "header.q-group-head",
            {},
            h(
                "div.q-grow",
                {},
                h("h2.q-group-title", {}, title),
                description ? h("p.q-dim", {}, description) : null,
            ),
            action,
        ),
        body,
    );
}

/** A boxed list: rows inside one rounded box, split by hairlines. */
export function list(...rows: Child[]): HTMLDivElement {
    return h("div.q-list", {}, ...rows);
}

/** A list row: title and subtitle on the left, an optional control on the right. */
export function row(
    title: string,
    subtitle: string | null,
    control: Node | null,
): HTMLElement {
    return h(
        "div.q-list-row",
        {},
        h(
            "div.q-row-text",
            {},
            h("div.q-row-title", {}, title),
            subtitle ? h("div.q-dim", {}, subtitle) : null,
        ),
        control ? h("div.q-row-control", {}, control) : null,
    );
}

/** A list row whose control is too wide to sit beside its title, so it goes underneath. */
export function blockRow(
    title: string,
    subtitle: string | null,
    ...content: Child[]
): HTMLElement {
    return h(
        "div.q-list-row.q-list-row-block",
        {},
        h(
            "div.q-row-text",
            {},
            h("div.q-row-title", {}, title),
            subtitle ? h("div.q-dim", {}, subtitle) : null,
        ),
        ...content,
    );
}

export function emptyState(
    kind: IconKind,
    title: string,
    hint: string,
): HTMLElement {
    return h(
        "div.q-empty",
        {},
        icon(kind, 44),
        h("div.q-title", {}, title),
        h("div.q-dim", {}, hint),
    );
}

export function chip(label: string, on: boolean): HTMLElement {
    return h("span.q-chip", { class: on ? "on" : "" }, label);
}

export function toggle(
    checked: boolean,
    onChange: (checked: boolean) => void,
    label: string,
): HTMLLabelElement {
    const input = h("input", { type: "checkbox", "aria-label": label });
    input.checked = checked;
    input.addEventListener("change", () => onChange(input.checked));
    return h("label.q-switch", {}, input, h("span.q-switch-track", {}));
}

/** Errors arrive lowercase from every layer ("cannot reach quavad: ..."); show them as sentences. */
export function sentence(text: string): string {
    return text ? text.charAt(0).toUpperCase() + text.slice(1) : text;
}

export function errorText(error: unknown): string {
    if (error instanceof Error) return error.message;
    if (typeof error === "string") return error;
    return String(error);
}

export function formatTime(microseconds: number): string {
    const seconds = microseconds > 0 ? Math.floor(microseconds / 1_000_000) : 0;
    return `${Math.floor(seconds / 60)}:${String(seconds % 60).padStart(2, "0")}`;
}

/** Like g_format_size: decimal units, one decimal place. */
export function formatSize(bytes: number): string {
    if (bytes < 1000) return `${bytes} bytes`;
    const units = ["kB", "MB", "GB", "TB", "PB"];
    let value = bytes;
    let unit = -1;
    while (value >= 1000 && unit < units.length - 1) {
        value /= 1000;
        unit++;
    }
    return `${value.toFixed(1)} ${units[unit]}`;
}

/** Replaces children only when the content key changed, so open menus and focus survive polling. */
export function renderIfChanged(
    container: HTMLElement & { _snapshot?: string },
    snapshot: string,
    render: () => Node[],
): void {
    if (container._snapshot === snapshot) return;
    container._snapshot = snapshot;
    container.replaceChildren(...render());
}

/* ---- Toast ---------------------------------------------------------------- */

let toastTimer: number | undefined;

export function toast(message: string): void {
    const element = document.getElementById("toast")!;
    element.textContent = sentence(message);
    element.classList.add("visible");
    window.clearTimeout(toastTimer);
    toastTimer = window.setTimeout(
        () => element.classList.remove("visible"),
        4000,
    );
}

/* ---- Busy sweep under the title bar --------------------------------------- */

let busyCount = 0;
let busySince = 0;
let busyHide: number | undefined;
const MIN_VISIBLE_MS = 650; // quick answers would otherwise flash by unseen

export function busyBegin(): void {
    window.clearTimeout(busyHide);
    if (busyCount++ === 0) busySince = performance.now();
    document.getElementById("progress")!.classList.add("visible");
}

export function busyEnd(): void {
    if (busyCount === 0 || --busyCount > 0) return;
    const remaining = MIN_VISIBLE_MS - (performance.now() - busySince);
    busyHide = window.setTimeout(
        () => {
            if (busyCount === 0)
                document
                    .getElementById("progress")!
                    .classList.remove("visible");
        },
        Math.max(0, remaining),
    );
}

/* ---- Dialogs ---------------------------------------------------------------- */

/**
 * Shows a modal question. Resolves true for the confirm button, false for
 * cancel, Escape or a click outside.
 */
export function confirmDialog(options: {
    title: string;
    detail: string;
    confirm: string;
    danger?: boolean;
    code?: string;
}): Promise<boolean> {
    return new Promise((resolve) => {
        const finish = (answer: boolean) => {
            document.removeEventListener("keydown", onKey, true);
            overlay.remove();
            resolve(answer);
        };
        const onKey = (event: KeyboardEvent) => {
            if (event.key === "Escape") {
                event.preventDefault();
                finish(false);
            }
        };

        const confirmButton = textButton(
            options.confirm,
            () => finish(true),
            options.danger ? "danger" : "primary",
        );
        const cancelButton = textButton("Cancel", () => finish(false));
        const dialog = h(
            "div.q-dialog",
            { role: "alertdialog", "aria-modal": "true" },
            h("h2.q-dialog-title", {}, options.title),
            h("p.q-body", {}, options.detail),
            options.code ? h("div.q-code", {}, options.code) : null,
            h("div.q-dialog-buttons", {}, cancelButton, confirmButton),
        );
        const overlay = h(
            "div.q-overlay",
            {
                onclick: (event: Event) => {
                    if (event.target === overlay) finish(false);
                },
            },
            dialog,
        );

        document.addEventListener("keydown", onKey, true);
        document.body.append(overlay);
        // A destructive action defaults to Cancel; pairing defaults to Pair.
        (options.danger ? cancelButton : confirmButton).focus();
    });
}

/* ---- Dropdown ------------------------------------------------------------- */

export type Option = { value: string; label: string };

export interface Dropdown {
    element: HTMLElement;
    value: string;
    setOptions(options: Option[]): void;
}

/**
 * A select drawn by the app. A native <select> opens a GTK popup under
 * WebKitGTK that ignores the app's theme, so this one draws its own menu.
 * The menu is position: fixed, so boxed lists (overflow: hidden) don't clip it.
 */
export function dropdown(
    label: string,
    options: Option[],
    value: string,
    onChange: (value: string) => void,
): Dropdown {
    let items = options;
    let current = value;
    let watch: number | undefined;
    const text = h("span.q-ellipsis", {});
    const button = h(
        "button.q-button.q-dropdown",
        {
            "aria-haspopup": "listbox",
            "aria-expanded": "false",
            "aria-label": label,
            onclick: () => (menu.isConnected ? close() : open()),
        },
        text,
        icon("chevron", 16),
    );
    const menu = h("div.q-menu.q-dropdown-menu", {
        role: "listbox",
        "aria-label": label,
    });

    function paint(): void {
        const chosen = items.find((o) => o.value === current) ?? items[0];
        if (chosen) current = chosen.value;
        text.textContent = chosen?.label ?? "";
    }

    function open(): void {
        menu.replaceChildren(
            ...items.map((o) =>
                h(
                    "button.q-menu-item",
                    {
                        role: "option",
                        "aria-selected": String(o.value === current),
                        onclick: () => choose(o.value),
                    },
                    h("span.q-grow", {}, o.label),
                    o.value === current ? icon("check", 16) : null,
                ),
            ),
        );
        document.body.append(menu);
        const box = button.getBoundingClientRect();
        menu.style.minWidth = `${box.width}px`;
        menu.style.top = `${box.bottom + 4}px`;
        menu.style.right = `${document.documentElement.clientWidth - box.right}px`;
        // Flip above the button when the window is too short below it.
        if (menu.getBoundingClientRect().bottom > window.innerHeight - 8)
            menu.style.top = `${box.top - 4 - menu.offsetHeight}px`;
        button.setAttribute("aria-expanded", "true");
        (
            menu.querySelector('[aria-selected="true"]') as HTMLElement | null
        )?.focus();
        document.addEventListener("pointerdown", onOutside, true);
        document.addEventListener("keydown", onKey, true);
        window.addEventListener("resize", close);
        document.getElementById("scroller")?.addEventListener("scroll", close);
        // A page re-render can replace the button; don't leave its menu floating.
        watch = window.setInterval(() => {
            if (!button.isConnected) close();
        }, 500);
    }

    function close(): void {
        if (!menu.isConnected) return;
        menu.remove();
        window.clearInterval(watch);
        button.setAttribute("aria-expanded", "false");
        document.removeEventListener("pointerdown", onOutside, true);
        document.removeEventListener("keydown", onKey, true);
        window.removeEventListener("resize", close);
        document
            .getElementById("scroller")
            ?.removeEventListener("scroll", close);
    }

    function choose(next: string): void {
        close();
        button.focus();
        if (next === current) return;
        current = next;
        paint();
        onChange(next);
    }

    function onOutside(event: Event): void {
        const target = event.target as Node;
        if (!menu.contains(target) && !button.contains(target)) close();
    }

    function onKey(event: KeyboardEvent): void {
        const buttons = [
            ...menu.querySelectorAll<HTMLButtonElement>(".q-menu-item"),
        ];
        const at = buttons.indexOf(document.activeElement as HTMLButtonElement);
        if (event.key === "Escape") {
            event.preventDefault();
            event.stopPropagation();
            close();
            button.focus();
        } else if (event.key === "ArrowDown" || event.key === "ArrowUp") {
            event.preventDefault();
            const step = event.key === "ArrowDown" ? 1 : -1;
            buttons[(at + step + buttons.length) % buttons.length]?.focus();
        } else if (event.key === "Tab") {
            close();
        }
    }

    paint();
    return {
        element: button,
        get value() {
            return current;
        },
        set value(next: string) {
            current = next;
            paint();
        },
        setOptions(next: Option[]) {
            items = next;
            paint();
        },
    };
}
