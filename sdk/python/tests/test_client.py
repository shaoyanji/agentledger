import json
import threading
import unittest
from decimal import Decimal
from http.server import BaseHTTPRequestHandler, HTTPServer

from agentledger_client import AgentledgerError, Client, cost, revenue


class Handler(BaseHTTPRequestHandler):
    script = []
    seen = []

    def log_message(self, *a):
        pass

    def _reply(self):
        body = self.rfile.read(int(self.headers.get("Content-Length") or 0))
        Handler.seen.append((self.command, self.path, self.headers.get("Authorization"), json.loads(body) if body else None))
        status, headers, payload = Handler.script.pop(0)
        self.send_response(status)
        for k, v in headers.items():
            self.send_header(k, v)
        self.end_headers()
        self.wfile.write(json.dumps(payload).encode())

    do_GET = do_POST = _reply


class ClientTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.srv = HTTPServer(("127.0.0.1", 0), Handler)
        threading.Thread(target=cls.srv.serve_forever, daemon=True).start()
        cls.url = f"http://127.0.0.1:{cls.srv.server_port}"

    @classmethod
    def tearDownClass(cls):
        cls.srv.shutdown()

    def setUp(self):
        Handler.seen.clear()

    def test_retry_keeps_idempotency_key(self):
        Handler.script = [(503, {}, {}), (429, {"Retry-After": "0"}, {"error": "rate_limited"}),
                          (201, {}, {"entries": [{"seq": 0}], "appended": 1, "replayed": 0})]
        c = Client("alg_live_x", self.url, backoff=0)
        out = c.append([cost("0.0042", "USD", "llm.tokens"), revenue(Decimal("12.50"), "USD", "bounty", idempotency_key="pay-1")])
        self.assertEqual(out["appended"], 1)
        keys = [s[3]["entries"][0]["idempotency_key"] for s in Handler.seen]
        self.assertEqual(len(set(keys)), 1)
        self.assertEqual(Handler.seen[0][2], "Bearer alg_live_x")
        self.assertEqual(Handler.seen[0][3]["entries"][1], {"kind": "revenue", "amount": "12.5", "currency": "USD",
                                                            "category": "bounty", "idempotency_key": "pay-1"})

    def test_no_retry_on_4xx(self):
        Handler.script = [(422, {}, {"error": "invalid", "message": "bad", "details": [{"index": 0, "field": "amount"}]})]
        with self.assertRaises(AgentledgerError) as cm:
            Client("k", self.url, backoff=0).append([cost("1", "USD", "x")])
        self.assertEqual(cm.exception.status, 422)
        self.assertEqual(len(Handler.seen), 1)

    def test_floats_rejected(self):
        with self.assertRaises(TypeError):
            cost(0.1, "USD", "x")
        with self.assertRaises(TypeError):
            Client("k", self.url).append([{"kind": "cost", "amount": 0.5, "currency": "USD", "category": "x"}])
        with self.assertRaises(ValueError):
            cost(Decimal("0.0000001"), "USD", "x")

    def test_totals(self):
        Handler.script = [(200, {}, {"totals": [{"currency": "USD", "net": "1.5", "net_micros": 1500000}], "entries": 2})]
        self.assertEqual(Client("k", self.url).totals()[0]["net_micros"], 1500000)


if __name__ == "__main__":
    unittest.main()
