# gowire

[![CI](https://github.com/escalopa/gowire/actions/workflows/ci.yml/badge.svg)](https://github.com/escalopa/gowire/actions/workflows/ci.yml)

A [TypeScript 7.1 content mapper](https://www.typescriptlang.org/docs/handbook/content-mappers/implementation.html)
that lets you import Go types straight into TypeScript:

```ts
import type { UserRequest } from "@backend/user.go";
```

The generated types follow `encoding/json` rules (tags, `omitempty`, pointers, …),
so your frontend is type-checked against what your Go backend actually sends and
receives. No separate codegen step to forget.

> **Status:** early development. Nothing is usable yet; follow the pull requests
> for progress.

## Development

Requirements: Go 1.27.5 or newer (an older `go` command downloads it automatically), `make`.

```sh
make          # tidy check, lint and tests (what CI runs)
make test     # tests with the race detector
make lint     # golangci-lint
make build    # builds ./bin/gowire
make help     # list all targets
```

Every change goes through a pull request, and CI must pass before merging.

## License

[MIT](LICENSE)
