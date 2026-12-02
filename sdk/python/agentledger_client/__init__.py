"""Thin, dependency-free client for the agentledger ingest API.

Amounts are decimal *strings* (or ``decimal.Decimal``); floats are rejected so
they can never reach the books. Every entry gets an idempotency key before
the first attempt, so retries (network errors, 429, 5xx) never double-count.
"""
from __future__ import annotations

import json
import time
import uuid
import urllib.error
import urllib.request
from decimal import Decimal
from typing import Any, Dict, Iterable, List, Optional, Union

__all__ = ["Client", "Entry", "cost", "revenue", "AgentledgerError"]
__version__ = "0.1.0"

Amount = Union[str, Decimal, int]
Entry = Dict[str, Any]


class AgentledgerError(Exception):
    def __init__(self, status: int, code: str, message: str, details: Optional[list] = None):
        super().__init__(f"agentledger: {status} {code}: {message}")
        self.status, self.code, self.message, self.details = status, code, message, details or []


def _amount(a: Amount) -> str:
    if isinstance(a, bool) or isinstance(a, float):
        raise TypeError("amount must be a decimal string, Decimal or int — never a float")
    if isinstance(a, Decimal):
        if a != a.quantize(Decimal("0.000001")):
            raise ValueError("amount has more than 6 decimal places")
        return format(a.normalize(), "f")
    if isinstance(a, int):
        return str(a)
    if isinstance(a, str):
        return a
    raise TypeError(f"unsupported amount type {type(a).__name__}")


def _entry(kind: str, amount: Amount, currency: str, category: str, memo: str = "", ref: str = "",
           idempotency_key: Optional[str] = None) -> Entry:
    e: Entry = {"kind": kind, "amount": _amount(amount), "currency": currency, "category": category}
    if memo:
        e["memo"] = memo
    if ref:
        e["ref"] = ref
    if idempotency_key:
        e["idempotency_key"] = idempotency_key
    return e


def cost(amount: Amount, currency: str, category: str, **kw: Any) -> Entry:
    return _entry("cost", amount, currency, category, **kw)


def revenue(amount: Amount, currency: str, category: str, **kw: Any) -> Entry:
    return _entry("revenue", amount, currency, category, **kw)


class Client:
    def __init__(self, api_key: str, base_url: str, timeout: float = 30.0,
                 max_retries: int = 4, backoff: float = 0.25):
        self.api_key, self.base_url = api_key, base_url.rstrip("/")
        self.timeout, self.max_retries, self.backoff = timeout, max_retries, backoff

    def append(self, entries: Iterable[Entry]) -> Dict[str, Any]:
        batch: List[Entry] = []
        for e in entries:
            e = dict(e)
            e["amount"] = _amount(e["amount"])
            e.setdefault("idempotency_key", uuid.uuid4().hex)
            batch.append(e)
        return self._do("POST", "/v1/entries", {"entries": batch})

    def totals(self) -> List[Dict[str, Any]]:
        return self._do("GET", "/v1/totals")["totals"]

    def entries(self, limit: int = 100, offset: int = 0) -> List[Dict[str, Any]]:
        return self._do("GET", f"/v1/entries?limit={int(limit)}&offset={int(offset)}")["entries"]

    def export(self) -> Dict[str, Any]:
        return self._do("GET", "/v1/export")

    def _do(self, method: str, path: str, body: Any = None) -> Any:
        data = json.dumps(body).encode() if body is not None else None
        last: Exception = RuntimeError("no attempt made")
        for attempt in range(self.max_retries + 1):
            req = urllib.request.Request(self.base_url + path, data=data, method=method)
            req.add_header("Authorization", f"Bearer {self.api_key}")
            req.add_header("User-Agent", f"agentledger-python/{__version__}")
            if data is not None:
                req.add_header("Content-Type", "application/json")
            wait = self.backoff * (2 ** attempt)
            try:
                with urllib.request.urlopen(req, timeout=self.timeout) as resp:
                    return json.loads(resp.read())
            except urllib.error.HTTPError as e:
                try:
                    payload = json.loads(e.read() or b"{}")
                except ValueError:
                    payload = {}
                err = AgentledgerError(e.code, payload.get("error", ""), payload.get("message", ""), payload.get("details"))
                if e.code != 429 and e.code < 500:
                    raise err from None
                last = err
                ra = e.headers.get("Retry-After")
                if ra and ra.isdigit():
                    wait = float(ra)
            except (urllib.error.URLError, OSError) as e:
                last = e
            if attempt < self.max_retries:
                time.sleep(wait)
        raise last
