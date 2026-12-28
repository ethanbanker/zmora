# Recipes for zmora land

Each file here says how one piece of board work goes live by itself: which files the agent
hands in, how they are checked, where they go, how the program is tested with them and how
each place it is put is checked. See `cmd/zmora/land.go` and `docs/guide/agents.md`.

Make the work with `zmora work add TITLE --agent NAME --lands`; put its id in a recipe
here. A recipe of kind `look` goes live without a yes, but only if every file it names is
under `look_paths` of the configuration (the web page's own files, never a program).
Anything else is tested and waits for `zmora land --yes WORK`.

The checks, tests and smoke commands run in a copy of what runs now, so the scripts they
name have to be in that commit.
