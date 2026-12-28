# Правила для агентов

- Правила разработки, сборка и тесты: [CONTRIBUTING.md](CONTRIBUTING.md).
- Если меняешь ответ, параметр или инструмент, сверь сборку с прошлым выпуском: `go build -o mcp-1c ./cmd/mcp-1c`, затем `python tests/release_scan/scan.py --binary ./mcp-1c --source .`. При коде 1 исправь то, что названо в сводке. Остальные коды описаны в [инструкции к сверке](tests/release_scan/README.md).
