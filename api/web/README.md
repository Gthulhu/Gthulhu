# Gthulhu React SPA

This is the React Single Page Application version of the Gthulhu eBPF Scheduler Control Interface.

## Project Structure

```
react-app/
├── public/
│   └── logo.png              # Logo image
├── src/
│   ├── components/
│   │   ├── cards/
│   │   │   ├── HealthCard.jsx
│   │   │   ├── UserProfileCard.jsx
│   │   │   ├── IntentsCard.jsx
│   │   │   ├── StrategiesCard.jsx
│   │   │   ├── UsersCard.jsx
│   │   │   ├── RolesCard.jsx
│   │   │   └── PodsCard.jsx
│   │   ├── modals/
│   │   │   ├── LoginModal.jsx
│   │   │   ├── ConfigModal.jsx
│   │   ├── Header.jsx
│   │   ├── Footer.jsx
│   │   ├── Dashboard.jsx
│   │   └── ToastContainer.jsx
│   ├── context/
│   │   └── AppContext.jsx     # Global state management
│   ├── styles/
│   │   └── index.css          # Original styles (fully preserved)
│   ├── App.jsx
│   └── main.jsx
├── index.html
├── package.json
├── vite.config.js
└── README.md
```

## Installation & Running

### Development Mode

```bash
# Navigate to the react-app directory
cd /home/ianchen0119/Gthulhu/api/web/static/react-app

# Install dependencies
npm install

# Start the development server
npm run dev
```

The development server will run at http://localhost:3000 and automatically proxy API requests to:
- Manager API: http://localhost:8080
- Decision Maker API: http://localhost:8081

### Production Build

```bash
# Build for production
npm run build

# Preview the build
npm run preview
```

## Scheduler health

The Nodes page and each node's detail page show the latest scheduler status.
**Not applied** means the daemon is still using its startup configuration.
A scheduler error or forced fallback still takes priority during startup.
**Error** means the request or apply failed. **EEVDF fallback** appears only
when the node explicitly reports it. **Scheduler error** shows the last error
on hover. Once that error clears, a refresh shows **OK** even if the restart
count is still positive. **Drift** tracks configuration differences separately.

From `api/web`, run `npm test` to check the status rules or
`VITE_USE_MOCK=true npm run dev` to view all five scenarios locally.

## Live updates

The dashboard opens `GET /api/v1/events` with `fetch()` and an
`Authorization: Bearer <token>` header (never a token in the URL), using a
small SSE parser that handles heartbeats, multi-line data and chunk
boundaries. The stream reconnects with exponential backoff (1 s to 30 s with
jitter) and resets after 45 s without any received data. A small indicator in
the top bar shows when live updates are disconnected.

- Important changes appear as toasts (info/success 5 s, warning 10 s, errors
  stay until dismissed). At most three are visible at once; all stay in the
  notification drawer with their time and grouping count, up to 50 entries.
- `snapshot` and `scheduler.status` update live node states silently. A
  `resource.changed` event tells open pages to refetch; it never shows a toast.
- Repeats for the same event type and node update one toast with a counter.
  Recoveries (fallback cleared, Decision Maker online, node Ready) replace the
  matching problem toast.

With `VITE_USE_MOCK=true npm run dev`, the mock event stream sends a snapshot
first and then periodic sample events (scheduler restart, readiness, Decision
Maker, EEVDF fallback recovery, config apply and resource changes) every 4 s.

## Compatibility with Original Version

This React version maintains full compatibility with the original HTML/JS version:
- Visual appearance (using the same CSS)
- Functional behavior (same API calls and state management)
- User experience (same interaction patterns)

## API Proxy Configuration

The API proxy for development is configured in `vite.config.js`:

```javascript
server: {
  port: 3000,
  proxy: {
    '/api': 'http://localhost:8080',
    '/health': 'http://localhost:8080',
    '/version': 'http://localhost:8080'
  }
}
```

To connect to a different backend, use the API Config feature in the application.

## Tech Stack

- React 18
- Vite 5
- Native CSS (preserving original styles)
