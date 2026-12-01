# Runs INSIDE the Jupyter kernel (sent by the Go client; never on the desktop).
# Installs one chemotion_api release into <root>/<tag> with the kernel's own pip.
def _ca_provision(root, tag, version, timeout=900):
    import json, os, pathlib, shutil, subprocess, sys, time
    started = time.monotonic()
    base = pathlib.Path(os.path.expanduser(root))
    target = base / tag
    wanted = f"chemotion_api-{version}.dist-info"
    done = target / ".ca-complete"
    if (target / wanted).is_dir() and done.is_file():
        return {"ok": True, "cached": True, "target": str(target), "seconds": time.monotonic() - started,
                "python": sys.version.split()[0], "log": ""}
    base.mkdir(parents=True, exist_ok=True)
    work = base / f".{tag}.tmp-{os.getpid()}"
    shutil.rmtree(work, ignore_errors=True)
    command = [sys.executable, "-m", "pip", "install", "--target", str(work), "--no-input",
               "--disable-pip-version-check", "--quiet", f"chemotion-api=={version}"]
    try:
        proc = subprocess.run(command, capture_output=True, text=True, timeout=timeout)
    except subprocess.TimeoutExpired:
        shutil.rmtree(work, ignore_errors=True)
        return {"ok": False, "error": f"pip timed out after {timeout} s", "seconds": time.monotonic() - started}
    if proc.returncode != 0 or not (work / wanted).is_dir():
        shutil.rmtree(work, ignore_errors=True)
        return {"ok": False, "error": (proc.stderr or proc.stdout)[-1500:], "seconds": time.monotonic() - started}
    (work / ".ca-complete").write_text(version, encoding="utf-8")
    shutil.rmtree(target, ignore_errors=True)
    os.replace(work, target)
    return {"ok": True, "cached": False, "target": str(target), "seconds": time.monotonic() - started,
            "python": sys.version.split()[0], "log": proc.stdout[-500:]}
