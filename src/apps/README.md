**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Nelvi application sources

Each directory is a `nelvi.app-source/v1` source package. Source packages are build inputs, not runtime installation artifacts.

RC3.0.9 marks all nine current Nelvi system apps as `prebuilt`. `nelvi-nar app` compiles each source package into a canonical `.napp` under `distributions/nelvi/artifacts/`.

The runtime image receives the finished artifacts only; it does not need these source directories to launch the apps.

## Release-selected source packages

`../release-implementations.json` maps the selected release implementation to app IDs and concrete source directories. The generated Core system-app catalog and repository NAR compiler use this same selection. Each selected manifest must match its declared ID and the selected release version. A distribution recipe must resolve every required application to a selected source; app ownership is still defined by the Core registry. A maintainer can register additional actual release profiles; installation administrators cannot choose application implementations independently of the release contract.
