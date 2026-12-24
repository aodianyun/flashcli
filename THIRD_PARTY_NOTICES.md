# Third-party notices

flashcli's host and bundles are Apache-2.0 unless a bundle says otherwise. This
file lists binaries and libraries that flashcli **downloads or redistributes**
and whose licences require attribution.

## conpty (Windows pseudo console)

- Upstream: https://github.com/UserExistsError/conpty
- Version: `v0.1.4` (declared in `go/go.mod`)
- Licence: MIT
- How flashcli uses it: linked into Windows host builds so captured `uv`
  installer commands can run on a ConPTY pseudo console and report package
  download progress.

```text
MIT License

Copyright (c) 2020 UserExistsError

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## m314dl (download accelerator, optional)

- Upstream: https://github.com/m314dev/m314dl
- Version: `0.3.19` (pinned in `go/internal/m314dl/m314dl.go`)
- Licence: MIT
- How flashcli uses it: the host resolves or downloads the release binary at
  runtime and drives it over its local RPC API. It is **not** linked into the
  Go binary, and flashcli does not copy its source. The release assets that
  `scripts/mirror_m314dl.sh` mirrors to Gitee are redistributed unmodified,
  together with this notice and the upstream `LICENSE` file.

```text
MIT License

Copyright (c) 2026 mohamed

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

## Swagger UI (embedded API reference)

- Upstream: https://github.com/swagger-api/swagger-ui
- Version: `5.36.0` (built files from the `swagger-ui-dist` package)
- Licence: Apache-2.0
- How flashcli uses it: `swagger-ui.css` and `swagger-ui-bundle.js` are vendored
  unmodified under `go/internal/server/web/swagger/`, embedded in the
  flashserver binary, and served at `/ui/swagger/*`; `/docs` loads them to
  render `/openapi.yaml`. The upstream `LICENSE` and
  `swagger-ui-bundle.js.LICENSE.txt` are kept next to the files.
