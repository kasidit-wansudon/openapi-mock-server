#!/bin/bash
# init.sh — Scaffold Go project structure for openapi-mock-server
set -e

MODULE="github.com/kasidit-wansudon/openapi-mock-server"
echo "Scaffolding $MODULE..."

# Create directory structure
mkdir -p cmd/openapi-mock-server
mkdir -p internal/core
mkdir -p internal/handler
mkdir -p internal/service
mkdir -p internal/repository
mkdir -p pkg/client
mkdir -p pkg/types
mkdir -p migrations
mkdir -p examples
mkdir -p docs
mkdir -p config

# go.mod
cat > go.mod << EOF
module github.com/kasidit-wansudon/openapi-mock-server

go 1.22

require (
    github.com/gin-gonic/gin v1.9.1
    github.com/redis/go-redis/v9 v9.3.0
    github.com/jmoiron/sqlx v1.3.5
    go.uber.org/zap v1.26.0
    github.com/spf13/viper v1.18.0
)
EOF

# cmd main.go
cat > cmd/openapi-mock-server/main.go << 'EOF'
package main

import (
    "fmt"
    "log"
)

// main is the entry point for openapi-mock-server
func main() {
    fmt.Println("Starting openapi-mock-server...")
    log.Println("Service initialized")
}
EOF

# config/config.yaml
cat > config/config.yaml << 'EOF'
app:
  name: openapi-mock-server
  env: development
  port: 8080
database:
  host: localhost
  port: 5432
  name: openapi-mock-server_db
EOF

# .gitignore
cat > .gitignore << 'EOF'
# Go binaries
/bin/
*.exe
*.test
*.out
# Env
.env
config/local.yaml
# Vendor
/vendor/
EOF

echo "✅ $MODULE scaffold complete!"
echo "Next: go mod tidy && go run ./cmd/openapi-mock-server"
