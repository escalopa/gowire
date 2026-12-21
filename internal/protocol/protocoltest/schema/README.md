# Vendored protocol schema

`contentmapper.schema.json` is copied unmodified from the `typescript` npm
package, version **7.1.2** (`schemas/contentmapper.schema.json`).

- Copyright Microsoft Corporation, licensed under the
  [Apache License 2.0](https://github.com/microsoft/TypeScript/blob/main/LICENSE.txt).
- Tests use it to check that every response gowire sends matches the protocol.

To update it, change `TS_VERSION` in the Makefile, run the command below, and
update the version above:

```sh
make schema
```
