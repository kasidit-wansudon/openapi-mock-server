# openapi-mock-server

Parse an OpenAPI 3.x spec and instantly spin up a mock HTTP server. Generates realistic fake responses from JSON schemas, validates incoming requests, and supports proxy + record mode.

[![Go Version](https://img.shields.io/badge/Go-1.21+-blue)](https://golang.org)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](LICENSE)

## Features

- Parse OpenAPI 3.x YAML or JSON spec
- Auto-generate routes from `paths` definitions
- Generate realistic fake data from response schemas (faker)
- Request validation: wrong params/headers/body → 422 with details
- `x-mock-response` extension for custom static responses
- Proxy mode: forward to real API + record responses
- Replay recorded responses (for offline testing)
- CORS headers for frontend development

## Installation

```bash
go install github.com/kasidit-wansudon/openapi-mock-server/cmd/mock-server@latest
```

## Quick Start

```bash
# Start mock server from OpenAPI spec
mock-server --spec openapi.yaml --port 8080

# With request validation enabled
mock-server --spec openapi.yaml --port 8080 --validate-requests

# Proxy to real API + record
mock-server --spec openapi.yaml --port 8080 \
  --proxy https://api.example.com \
  --record ./recordings/
```

## OpenAPI Spec Example

```yaml
# openapi.yaml
openapi: "3.0.3"
info:
  title: Orders API
  version: "1.0.0"
paths:
  /orders:
    get:
      summary: List orders
      parameters:
        - name: status
          in: query
          schema:
            type: string
            enum: [pending, shipped, delivered]
        - name: page
          in: query
          schema:
            type: integer
            minimum: 1
      responses:
        "200":
          content:
            application/json:
              schema:
                type: object
                properties:
                  data:
                    type: array
                    items:
                      $ref: '#/components/schemas/Order'
                  meta:
                    $ref: '#/components/schemas/Pagination'

  /orders/{id}:
    get:
      parameters:
        - name: id
          in: path
          required: true
          schema:
            type: integer
      responses:
        "200":
          content:
            application/json:
              schema:
                $ref: '#/components/schemas/Order'
        "404":
          description: Order not found

components:
  schemas:
    Order:
      type: object
      properties:
        id:         { type: integer, example: 1 }
        order_number: { type: string, example: "ORD-001" }
        status:     { type: string, enum: [pending, shipped, delivered] }
        total:      { type: number, format: float, example: 99.99 }
        created_at: { type: string, format: date-time }
```

## Generated Response Example

```json
GET /orders -> 200
{
  "data": [
    {
      "id": 4821,
      "order_number": "ORD-4821",
      "status": "shipped",
      "total": 124.50,
      "created_at": "2026-04-10T08:32:15Z"
    }
  ],
  "meta": {
    "total": 243,
    "per_page": 20,
    "current_page": 1
  }
}
```

## Custom Static Response (`x-mock-response`)

```yaml
paths:
  /auth/login:
    post:
      x-mock-response:
        status: 200
        body:
          token: "mock-jwt-token-for-testing"
          user:
            id: 1
            name: "Test User"
```

## Request Validation Error

```json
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
      "path": "total",
      "message": "must be a number, got string"
    }
  ]
}
```

## CLI Reference

| Flag | Description | Default |
|------|-------------|---------|
| `--spec FILE` | OpenAPI spec file (YAML or JSON) | required |
| `--port PORT` | Port to listen on | `8080` |
| `--validate-requests` | Validate incoming requests | `false` |
| `--proxy URL` | Proxy to real API URL | — |
| `--record DIR` | Record proxy responses | — |
| `--replay DIR` | Replay recorded responses | — |
| `--delay MS` | Add artificial latency | `0` |
| `--cors` | Add CORS headers | `true` |
| `--verbose` | Log all requests | `false` |

## Project Structure

```
openapi-mock-server/
├── cmd/mock-server/main.go
├── loader/spec_loader.go       # Parse OpenAPI 3.x YAML/JSON
├── router/router.go            # Generate routes from spec
├── responder/
│   ├── responder.go            # Select response strategy
│   └── generator.go            # Fake data from JSON Schema
├── validator/
│   ├── request_validator.go
│   └── response_validator.go
├── proxy/proxy.go              # Proxy + record mode
├── recorder/recorder.go        # Save/replay recordings
└── examples/
    ├── petstore.yaml
    └── orders-api.yaml
```

## Related Projects

- [laravel-api-scaffold](https://github.com/kasidit-wansudon/laravel-api-scaffold)
- [oak-cli](https://github.com/kasidit-wansudon/oak-cli) — `oak generate sdk`

## License

MIT
