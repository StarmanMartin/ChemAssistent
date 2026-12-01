def _ca_job(code, job_id, max_output):
    import base64, contextlib, json, os, pathlib, sys, time, traceback
    from IPython import get_ipython
    from IPython.utils.capture import capture_output

    def formatted(exc):
        # From the job's own code on: IPython's frames above it say nothing.
        if isinstance(exc, SyntaxError):
            return "".join(traceback.format_exception_only(type(exc), exc))
        tb = exc.__traceback__
        while tb is not None and "ipykernel_" not in tb.tb_frame.f_code.co_filename \
                and not tb.tb_frame.f_code.co_filename.startswith("<"):
            tb = tb.tb_next
        return "".join(traceback.format_exception(type(exc), exc, tb or exc.__traceback__))

    folder = pathlib.Path.cwd()
    exchange = folder.parent
    status = {"state": "running", "started": time.time()}

    def save(**changes):
        status.update(changes, updated=time.time())
        temporary = folder / f"{job_id}.json.tmp"
        temporary.write_text(json.dumps(status, default=str), encoding="utf-8")
        os.replace(temporary, folder / f"{job_id}.json")

    save()
    shell = get_ipython()
    shell.user_ns["exchange"] = exchange
    error, result, figures = "", None, []
    with open(folder / f"{job_id}.log", "w", buffering=1, encoding="utf-8") as log:
        with contextlib.redirect_stdout(log), contextlib.redirect_stderr(log), \
                capture_output(stdout=False, stderr=False, display=True) as captured:
            # capture_output() captures the last expression too; the shell's
            # own displayhook puts it into outcome.result.
            sys.displayhook = shell.displayhook
            try:
                outcome = shell.run_cell(code, store_history=False)
                failure = outcome.error_before_exec or outcome.error_in_exec
                if failure is not None:
                    error = formatted(failure)
                elif outcome.result is not None:
                    result = repr(outcome.result)[:max_output]
            except BaseException as exc:
                error = formatted(exc)
        for output in captured.outputs:
            png = output.data.get("image/png")
            if png is None:
                continue
            name = f"{job_id}_figure_{len(figures) + 1}.png"
            try:
                (exchange / name).write_bytes(png if isinstance(png, bytes) else base64.b64decode(png))
                figures.append(name)
            except (OSError, ValueError) as exc:
                print(f"Could not save a figure: {exc}", file=log)
    text = (folder / f"{job_id}.log").read_text(encoding="utf-8", errors="replace")
    save(state="failed" if error else "done", finished=time.time(), error=error[-max_output:], result=result,
         figures=figures, output=text[-max_output:], output_chars=len(text))
