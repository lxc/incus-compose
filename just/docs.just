# Docs site: MkDocs with the Material theme, sources in docs/.

# Serve the docs locally with live reload.
docs:
    mkdocs serve

# Build the docs site, failing on any warning.
docs-build:
    mkdocs build --strict

fix-docs:
    prettier --write .
    cd docs; prettier --write .
