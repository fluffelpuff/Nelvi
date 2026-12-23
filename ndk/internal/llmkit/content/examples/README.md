# Nelvi 1.0.0 — Example source projects

The source projects in this folder are compiled and validated by the NDK contract tests. They demonstrate basic packaging and the use of host functions, **not** an integrated runtime test.

```sh
ndk validate examples/hello-world
ndk build --source examples/hello-world
ndk validate examples/notifications
ndk build --source examples/notifications
```

`native-firefox-v2` demonstrates only the DEV signed APK manifest contract.
Its example publisher, app ID, logical repository IDs, package names, launcher
and resource requests do not identify an existing Firefox artifact or an
approved closure. Do not deploy it or use it to replace a user's existing
Firefox package. The v2 trusted resolver and installation integration remain
pending; Core rejects installation. A replacement must retain the actual
installed app ID, publisher trust and compatible profile/version.

```sh
ndk validate examples/native-firefox-v2
ndk build --source examples/native-firefox-v2
```
