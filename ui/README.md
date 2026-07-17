# HomeServ UI

## Development

Start the Go application with a fixed API port:

```powershell
go run ./cmd/homeserv --dev --port 8787
```

Then start Vite from this directory:

```powershell
npm ci
npm run dev
```

Vite proxies `/api` to `http://127.0.0.1:8787`. Override the target when needed:

```powershell
$env:HOMESERV_API_URL = 'http://127.0.0.1:9000'
npm run dev
```

## Checks

```powershell
npm run lint
npm run build
```
