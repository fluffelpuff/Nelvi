**English** · [Deutsch](WORKSPACE.de.md) · [简体中文](WORKSPACE.zh-CN.md)

# Nelvi Workspace 1.0.0

Nelvi Workspace has several independent display modes on top of shared, unchanged app runtime, organization and session services. The respective view changes no Core permission.

## Desktop Mode

The existing desktop user interface with freely movable and overlapping windows, taskbar, app menu and the familiar window actions stays unchanged. The display mode is **not** chosen in the desktop top bar.

On tablets, the same Desktop Mode adapts the controls automatically to the last actual finger or mouse interaction. On smartphones (up to and including 640 CSS pixels), Desktop Mode is shown as a mobile launcher. The launcher is not a separate workspace mode.

## Single App View

Single App View is an **independent workspace surface**. The administrator of the current organization sets an app ID. Only the windows of that app are shown, without freely selectable apps, classic desktop taskbar or app switcher. If the assigned app is not available in the user's app catalog, which is filtered on the server, an error message appears instead; Nelvi starts no alternative application.

The small Single App top bar allows changing the theme, signing out and opening a **settings modal**. In this view, settings open no additional desktop window. When the mode changes, existing app instances and their recovery data are kept in principle; the affected application is not restarted only because of the display. The desktop geometry is not overwritten by the Single App display.

## Organization-controlled display modes

In **Settings → General**, an authorized organization administrator sets the following values:

- **Default mode:** default for users without a choice of their own.
- **Allowed modes:** which views users may optionally choose (Desktop Mode, Single App View, Tab Mode, Sidebar Mode or released combinations).
- **App ID for Single App View:** an application currently available to the administrator; the app catalog still checks the individual release for every user.

By default only Desktop Mode is enabled. The organization defaults are stored in the Go Core and sent to the signed-in user with `settings.get`. Only if several modes are allowed does a personal mode selection appear in the user settings. Invalid, outdated or previously stored alternatives have no effect. Policy changes are reported to signed-in clients per organization.

The reserved workspace settings cannot be bypassed through the generic settings key/value write path. The backend checks the policy, the administrator role and the app assignment. These display limits do not replace the normal API, NAR and organization permissions.

## Tab Mode

Tab Mode is an independent workspace surface with a tab bar instead of a desktop taskbar and freely movable windows. Users can open several currently released applications through "Apps", switch between their running windows and close tabs. When closing app tabs, the existing protection for unsaved changes still applies. An app is opened only through the app catalog that is already filtered by organization and user; existing permissions are not bypassed.

The app instances and their programs keep running unchanged when the display mode changes. Stored desktop window geometries are kept. On narrow screens the tab bar scrolls horizontally; the desktop launcher is not shown in Tab Mode.

The organization administrator can set Tab Mode as default or as an allowed alternative. If it is not released, it is not offered and the Core does not accept it either. Settings open as a regular app in Tab Mode.

## Sidebar Mode

Sidebar Mode is an **independent workspace surface** with a fixed app navigation on the left, a search field and a central application area. The operating concept follows a clear, permanently visible navigation, as known from web-based collaboration platforms. It is not a second desktop taskbar. A slim top bar offers theme changes, settings and sign-out. On narrow displays, the navigation becomes a collapsible sidebar.

The navigation lists only apps from the authenticated Nelvi catalog filtered by organization. Instances that are already open are focused instead of creating new ones by default. Terminal and app windows keep their state; Desktop Mode window sizes are not overwritten when switching. The normal NAR, user and organization rights apply unchanged. The organization administrator can enable Sidebar Mode as default or as a released alternative.

## Dashboard Mode

Dashboard Mode is an independent workspace surface with a configurable start area. The widgets **Apps**, **Active applications**, **Clock** and **Account** can be arranged and enabled. A started app window takes up the central area and can be left again through the dashboard navigation. Desktop window geometries stay stored and are not overwritten.

## Architecture and usability

The app instances stay in a shared, permanently mounted Angular host. The visual surfaces **Single App**, **Tabs**, **Sidebar** and **Dashboard** have separate SCSS modules, while mobile safe areas and input profiles are managed together. In Single App View, the window manager also limits focus and interaction to the app ID from the organization policy. Windows that are not allowed are kept for a later return to the desktop, but are **inert** and hidden from assistive technologies. When leaving Single App, the previously focused window is selected again where possible.

For tablet input, dragging and resizing are tracked by the respective pointer ID; additional fingers do not end another gesture. A `pointercancel` resets aborted geometry changes. These changes are pure UI safeguards; the actual app authorization still takes place in the Core.

## Technical limits

A successful source and Go test proves neither a complete browser end-to-end test nor a successful Angular or Docker production build. Such checks must be accepted separately. The mobile view still runs in a web browser; native operating system gestures are not fully under Nelvi's control.
