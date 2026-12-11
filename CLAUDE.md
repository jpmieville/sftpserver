# CLAUDE.md

## Coding conventions

- Write all code in English: variable, function, type and file names must be English words, never French or any other language.
- Write all code comments and docstrings in English as well.
- Never catch broad exceptions such as `except Exception:` (or a bare `except:`). Catch only the specific exception types the code can raise and handle (e.g. `except (OSError, ValueError):`).
