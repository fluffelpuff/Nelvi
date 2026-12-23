**English** · [Deutsch](README.de.md) · [简体中文](README.zh-CN.md)

# Native APK release trust inputs

The existing service-controller Docker build fills this directory in its build
stage from the native architecture's APK keys in the official, digest-pinned
Alpine 3.22.0 image. Only public keys and an architecture marker are copied.
They are embedded in the resulting Go executable; no key is fetched at job
runtime or accepted from a manifest. This source directory deliberately has no
unverified key fallback. Source-only builds without the release bundle cannot
construct a Native v2 deployment policy.
