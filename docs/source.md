# Source

The source code and documentation for `incus-compose` both live in the main
repository on [GitHub](https://github.com/lxc/incus-compose), with documentation
located in the `docs/` directory.

The docs are plain Markdown, rendered to a static site with
[MkDocs](https://www.mkdocs.org/) and the
[Material](https://squidfunk.github.io/mkdocs-material/) theme. As a developer
you can run `just docs` to serve them locally with live reload, then open
http://127.0.0.1:8000. `just docs-build` builds the site and fails on any
warning.
