**English** · [Deutsch](NEXA.de.md) · [简体中文](NEXA.zh-CN.md)

# Nelvi 1.0.0 – Applications in Nexa

Nelvi applications and Compose pages are written in **Nexa**. User interface and logic are in one program. The Nexa compiler `nexac` compiles the source files (`.nxsh`) into a program (`.nxb`), which is stored in the app (`.napp`) and runs in the client in a virtual machine of its own per window. The Core runs no application logic.

The language itself is described in the Nexa documentation. This page describes what Nelvi adds.

## Minimal example

```text
@use nelvi "nelvi"

component Main() {
	fn greet() {
		nelvi::Notify("Hello from Nelvi", "success");
	}

	viewnml {
		<section title="Welcome" description="" icon="" variant="">
			<button label="Greet" icon="" tone="primary" presentation="normal" active={false} disabled={false} busy={false} on:click={greet} />
		</section>
	}
}
```

The program starts with the component `Main`. Further `.nxsh` files in the folder of the entry file are compiled with it.

## What Nelvi provides

The declarations are in `src/sdk/nexa` and, in every project created with `ndk create`, under `sdk/nexa`:

- `nelvi.nxsh`: functions and events with their data types (`nelvi::Name`).
- `nelvi-ui.nxsh`: the tags of the user interface.
- `nelvi-lib.nxsh`: ready-made building blocks and helper functions, themselves written in Nexa.

The NDK references (`NEXA_API.md`, `NEXA_COMPONENTS.md`) list all functions with their Core method and permission, and all tags.

## Core functions

Every Core function calls exactly one method of the [App API](APP-API.md). The Core checks sign-in, organization and permissions on every call. A function in the program is no promise of permission: the required permissions must be in `app.json` and granted to the user.

- Calls to the Core need `await` in an `async fn`.
- `nelvi::Name(…)` ends the handler on an error. `nelvi::TryName(…)` returns the error as second value.
- Free-form values such as settings or results of background jobs arrive as JSON text.

## Windows

All windows of an app use the same program. Every window has a virtual machine and a state of its own.

The Nexa VM is a finished program from the Nexa release. The Workspace loads and checks it once in the background right after sign-in. All windows use this loaded VM, so only the window's own instance still has to start. The service worker stores the VM after the first load. A window opened before the preload has finished waits for the same load.

- `nelvi::OpenWindow(windowType, parameters)` opens a window declared in the manifest. `nelvi::LaunchParameter(name)` reads a value passed to it there.
- `nelvi::SetCommand(…)` registers a command for the command palette, menu and keyboard shortcut. When it runs, the event `CommandInvoked` arrives with the ID of the command.
- `nelvi::PickFile(…)`, `nelvi::PickFiles(…)` and `nelvi::UploadFile(…)` use the Nelvi file dialog and need `nelvi.files.use`.
- `nelvi::Translate(key, parameters)` reads a text from the app's language files. When the user changes the language, the event `LocaleChanged` arrives; an app then reads its texts again instead of restarting the window, so that input is kept.
- `nelvi::SetUnsaved(true)` reports unsaved changes of the window. Closing the window, quitting the app and signing out then ask first; after saving or discarding, the app resets the value with `false`.

Events are received by the tag `<hostEvent name="CommandInvoked" on:raised={handler} />`; the name is given without `nelvi::`.

## User interface

The tags from `nelvi-ui.nxsh` are the only visible elements. HTML, custom style sheets, DOM access and JavaScript are not available. A tag names all its properties. Lists are built with `<for>` and a row component. Display variants are available to every app; the name or ID of an app triggers no special display.

Structure and behavior follow the [desktop UX standard](DESKTOP-UX.md).

## Limits

- The virtual machine runs in the browser sandbox and knows no credentials. Free network access, browser storage and Node.js modules are not reachable.
- A program may be at most 1 MiB in size (`MaxNexaProgramBytes`).
- Nelvi limits memory, run time and calls per window.
- A program runs only if it was built for the Nexa version of the Nelvi installation. This version is in `src/nexa-release.json`. `./nelvi.sh update-nexa` fetches the newest Nexa release, takes the checksums from its `SHA256SUMS`, compiles all apps and examples with the new compiler and writes the file only afterwards. During the Nexa beta the tag carries the label and the files keep the version, for example tag `v1.0.0-beta.2` with `nexa-1.0.0-…` files; `nexa-release.json` records both. A Nexa update therefore always comes with a new Nelvi version.
- `ndk validate` compiles the program and checks the permissions of its functions. The behavior of the app must be tested in Nelvi.

Source reference (internal monorepo): `src/sdk/nexa`, `src/frontend/src/app/apps/nexa`, `src/backend/internal/narsource/nexa.go`.
