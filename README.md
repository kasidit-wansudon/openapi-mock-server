# openapi-mock-server

Point `mock-server` at an OpenAPI file and the API exists: every path answers with data that fits its schema. Build the front end before the back end is there, or put the server in front of the real API to record its answers and see where they differ from the spec.

One binary, OpenAPI 3.0 and 3.1, YAML or JSON.

## Try it

```bash
git clone https://github.com/kasidit-wansudon/openapi-mock-server && cd openapi-mock-server
go install github.com/kasidit-wansudon/openapi-mock-server/cmd/mock-server@latest   # Go 1.24 or newer

mock-server --spec examples/orders-api.yaml --validate-requests
```

```console
$ curl localhost:8080/orders/42
{
  "created_at": "2026-01-13T11:25:58Z",
  "customer_id": 2904,
  "id": 42,
  ...
  "order_number": "ORD-7245",
  "status": "pending",
  "total": 46.58
}

$ curl localhost:8080/orders -H 'Content-Type: application/json' -d '{"total":"12","items":[{"sku":"A-1"}]}'
{
  "error": "Request validation failed",
  "details": [
    {
      "location": "body",
      "path": "customer_id",
      "message": "required field missing"
    },
    {
      "location": "body",
      "path": "items[0].quantity",
      "message": "required field missing"
    },
    {
      "location": "body",
      "path": "total",
      "message": "must be a number, got string"
    }
  ]
}
```

## Which answer you get

The status is the first 2xx of the operation. Ask for another one with a header: `Prefer: code=404`.

The body is the first of these that exists:

1. `x-mock-response` on the operation, a fixed answer of your own:

   ```yaml
   /auth/login:
     post:
       x-mock-response:
         status: 200
         headers: { X-Session: mock }
         body: { token: mock-token-for-testing }
   ```
2. the `example` (or first of the `examples`) of the media type
3. made-up data for the schema

Made-up data keeps to types, enums, formats, limits, `multipleOf`, `pattern`, `uniqueItems`, `allOf`, `oneOf` with discriminator, and so on. Names help: `email`, `city`, `created_at` or `price` look like what they are. An `example` in the schema is used as it is, but in a list only for the first item, so that the items differ.

The same request always gets the same answer, so a page does not change with every reload. `--seed 2` gives other data. The `id` in the path comes back in the body.

The header `X-Mock-Source` says where an answer came from: `static`, `example`, `generated`, `proxy` or `recording`.

There is no memory: an order you POST will not be in the list afterwards.

## Record and replay

```bash
# pass requests on, keep the answers
mock-server --spec openapi.yaml --proxy https://api.example.com --record ./recordings

# later, without a network
mock-server --spec openapi.yaml --replay ./recordings
```

One readable JSON file per different request (method, path, query, body), which you can edit and commit. Request headers and `Set-Cookie` are never written, and neither are query parameters that the spec declares as an API key. **The answers themselves are stored as they are**: look at them before you commit if they come from a system with real data. What has no recording is made up.

The path of a request is appended to the URL as it is. With `--proxy https://api.example.com/v1`, ask for `/orders`, not `/v1/orders`.

While proxying, the log shows every answer that does not fit the spec:

```
GET /things/{id} → 200 differs from the spec: n required field missing
```

## Flags

| Flag | Default | |
|---|---|---|
| `--spec FILE` | | required |
| `--port PORT` | `8080` | |
| `--host ADDRESS` | `127.0.0.1` | `0.0.0.0` lets other machines in |
| `--validate-requests` | off | 422 for wrong parameters and bodies |
| `--proxy URL` | | ask the real API |
| `--record DIR` | | save what `--proxy` returns |
| `--replay DIR` | | answer from recordings |
| `--delay MS` | `0` | wait before each answer |
| `--cors` | on | `--cors=false` to switch off. Pages on localhost may send cookies, others may not. With `--proxy`, the real API decides about pages that are not on localhost |
| `--seed N` | `1` | other made-up data |
| `--verbose` | off | log every request |

Paths work with and without the path of the `servers` entry: `/orders` and `/v1/orders`.

## Limits

- `$ref` works within one file. Bundle a spec that is spread over several files first. References to files or URLs are refused, not fetched.
- Security schemes are not enforced: no request is refused for a missing token.
- A request body may have up to 10 MB. JSON and URL-encoded forms are checked, multipart and XML bodies pass unchecked. A browser separates the parts of a multipart body with a new random string each time, so its recording is not found again. Object parameters are checked only in the `deepObject` style.
- XML and binary answers need an example.
- The generator does not know `not`, `if`, `contains`, `dependentRequired`, `patternProperties` and `propertyNames`. The validator does. An answer that breaks one of them is still sent, with an `X-Mock-Warning` header and a line in the log.
- Patterns use Go's regular expressions. One with a lookahead is not checked (the server says so at the start) and needs an example.

## Tests

```bash
go test -race ./...
```

The generator is tested against an independent JSON Schema validator, and the proxy against a local server that plays the real API.

## License

MIT
