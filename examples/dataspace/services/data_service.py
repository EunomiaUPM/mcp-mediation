#!/usr/bin/env python3
"""Mock data service published by the provider: 100 days of synthetic weather for Madrid as JSON rows."""

import datetime
import json
import math
import random
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from urllib.parse import parse_qs, urlparse

DAYS = 100
START = datetime.date(2026, 6, 1)


class WeatherSeries:
    """Deterministic daily series, so every run of the example returns the same rows."""

    @staticmethod
    def rows():
        rng = random.Random(42)
        out = []
        for i in range(DAYS):
            day = START + datetime.timedelta(days=i)
            season = math.sin((i - 10) / DAYS * math.pi)
            temp = round(22 + 9 * season + rng.uniform(-3, 3), 1)
            rain = round(max(0.0, rng.gauss(-1.5, 4)), 1)
            out.append({
                "date": day.isoformat(),
                "temperature_c": temp,
                "temperature_max_c": round(temp + rng.uniform(4, 8), 1),
                "temperature_min_c": round(temp - rng.uniform(5, 9), 1),
                "rain_mm": rain,
                "humidity_pct": int(min(98, max(15, 45 - 20 * season + rain * 3 + rng.uniform(-8, 8)))),
                "wind_kmh": round(abs(rng.gauss(12, 6)), 1),
            })
        return out


class Handler(BaseHTTPRequestHandler):
    ROWS = WeatherSeries.rows()

    def _json(self, code, payload):
        raw = json.dumps(payload).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(raw)))
        self.end_headers()
        self.wfile.write(raw)

    def do_GET(self):
        url = urlparse(self.path)
        if url.path == "/health":
            return self._json(200, {"status": "ok"})
        if url.path == "/weather":
            q = parse_qs(url.query)
            rows = self.ROWS
            if "from" in q:
                rows = [r for r in rows if r["date"] >= q["from"][0]]
            if "to" in q:
                rows = [r for r in rows if r["date"] <= q["to"][0]]
            if "limit" in q:
                rows = rows[: max(0, int(q["limit"][0]))]
            return self._json(200, rows)
        return self._json(404, {"error": "not found"})

    def log_message(self, fmt, *args):
        print("data-service:", fmt % args, flush=True)


if __name__ == "__main__":
    ThreadingHTTPServer(("0.0.0.0", 8080), Handler).serve_forever()
