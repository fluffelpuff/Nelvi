**English** · [Deutsch](TUI-SETUP.de.md) · [简体中文](TUI-SETUP.zh-CN.md)

# Nelvi host setup

Run `./nelvi.sh` to open the native Go host manager. Use `./nelvi.sh install`
for the installation wizard or `./nelvi.sh update` for an existing managed
instance. English is the default; German remains an explicit selection.

The wizard asks for the instance, organization, public URL, product functions
and administrator. There is no engine choice. Workspace and optional Compose
publishing are product features, not deployment architectures.

For technical inventory and verification use:

```sh
./nelvi.sh instances status --json
./nelvi.sh runtime audit --instance ID --json
```

All service operations target the verified inner daemon. Existing volume ownership and forward recovery contracts are mandatory.
No automatic conversion or deletion of unsupported historical installations
is performed. The desktop app build has its own build-only presentation.
See [Installation](../docs/public/INSTALLATION.md).
