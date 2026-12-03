# Compatibility fixtures

The files below `go/testdata/compat/<area>/` were recorded from the Python app while it was the
product (milestones G1–G9 of the Go port): prompts, tool definitions and answers, config and keyring
files, history, lessons, jobs, training records, element views, Markdown and result rendering. The Go
tests read them and must reproduce them byte for byte; they are the reference now that the Python app
is gone.

The generators (`make_<area>.py`, `go/internal/executor/testdata/make_answers.py`) and the frozen copy
of the Python modules they imported were removed after the cutover. They are in the tag
`python-final`; to regenerate a fixture from the Python app (only needed to check a suspected
difference to it):

```sh
git worktree add ../chemassistent-python-final python-final
cd ../chemassistent-python-final
# set up its venv as its CLAUDE.md says, then e.g.
.venv/bin/python go/testdata/compat/make_agent.py
```

At `python-final` the generators import the Python modules from the repository root (the frozen copy
came later and was identical). One difference: `make_lessons.py` there does not yet pin the lessons
header's date and chemotionapi commit (G9 added that), so its `lessons.md` differs from the committed
fixture in that line.

A change of behavior in Go is now made by changing the Go code and updating the fixture (and the
comment in its test saying why), not by regenerating it.
