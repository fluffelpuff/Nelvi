#!/usr/bin/env python3
"""Exercise the compiled NDK CLI and the complete .napp project build path."""
import argparse
import pathlib
import subprocess
import sys
import tempfile


def run(binary, *args):
    result = subprocess.run([str(binary), *map(str, args)], capture_output=True,
                            text=True, timeout=50)
    if result.returncode:
        raise RuntimeError(f"ndk {' '.join(map(str, args))} failed: {result.stderr[-1200:]}")
    return result.stdout


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--binary", required=True)
    args = parser.parse_args()
    binary = pathlib.Path(args.binary).resolve()
    if not binary.is_file():
        print(f"NDK binary does not exist: {binary}", file=sys.stderr)
        return 1
    with tempfile.TemporaryDirectory(prefix="nelvi-ndk-smoke-") as root:
        app_dir = pathlib.Path(root) / "sample"
        app_id = "org.nelvi.smoke"
        try:
            run(binary, "create", "--id", app_id, "--name", "Smoke", app_dir)
            run(binary, "validate", app_dir)
            run(binary, "build", "--source", app_dir)
            artifact = app_dir / "dist" / (app_id + ".napp")
            if not artifact.is_file() or not artifact.stat().st_size:
                raise RuntimeError("NDK build did not produce a non-empty .napp")
            run(binary, "validate", artifact)
            run(binary, "inspect", artifact)
            run(binary, "compatibility", "--source", app_dir, "--target", "1.0.0")
        except (OSError, RuntimeError, subprocess.TimeoutExpired) as exc:
            print("FAIL NDK smoke: " + str(exc), file=sys.stderr)
            return 1
    print("PASS NDK CLI: create, source validation, build, artifact validation, inspect, compatibility")
    return 0


if __name__ == "__main__":
    sys.exit(main())
