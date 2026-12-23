**English** · [Deutsch](TECHNICAL-SPECIFICATIONS.de.md) · [简体中文](TECHNICAL-SPECIFICATIONS.zh-CN.md)

# Nelvi 1.0.0 – Technical interfaces

The following documents are the **authoritative public technical documentation for Nelvi 1.0.0**. They describe implemented interfaces, not future functions. The documentation contract detects changes to the machine-checkable catalogs.

| Topic | Specification |
| --- | --- |
| Package format, source manifest and build | [NAR and NDK](NAR.md) |
| User interface and logic of apps | [Nexa](NEXA.md) |
| Core RPC, app callability and errors | [App API](APP-API.md) |
| Hierarchical tenant assignment | [Organizations](ORGANIZATIONS.md) |
| Permissions and security boundaries | [Permissions](PERMISSIONS.md) |

## Limits of validity

- Documented function names guarantee **no** individual permission. The server checks every request in the specific user, app and organization context.
- A package that built successfully or validated syntactically is not yet evidence of a faultless window start or of the complete execution of all handlers.
- The NDK source manifest (`app.json`), the binary artifact (NAR) and the Nexa program are three different layers; their fields must not be mixed.
- Existing technical documents outside the public area are source material for checks, but **not the guaranteed 1.0.0 interface**.

This documentation is still a release draft; final publication requires the checks under [Release approval](RELEASE.md).
