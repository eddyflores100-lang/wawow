# Contributing

Thanks for helping. Two rules make wawow what it is:

1. **No send paths.** `internal/guard` fails `make test` if a forbidden whatsmeow call appears. Don't work around it;
   PRs that weaken the guard won't be merged.
2. **No chat content in logs.** Only allowlisted fields reach the log handler.

## Dev setup (macOS)

```sh
brew install go sqlcipher
make test      # includes the read-only guard
make install   # builds ~/.local/bin/wawow
```

Good first issues are labelled [`good first issue`](https://github.com/aysakaysa/wawow/labels/good%20first%20issue).
Never commit real chat data; tests use synthetic messages only.
