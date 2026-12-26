"""Offline schema checks for TRD-004 HTTP and Outbox fixtures."""
import json
import sys
from pathlib import Path

from check_trade_contracts import API, SPEC, cases, document, resolve


def main(path):
    wire = json.loads(path.read_text(encoding="utf8"))
    spec = resolve(document(SPEC), SPEC)
    for name, file in (("PaymentSucceeded", "payment-succeeded"), ("AdminOperationRecorded", "admin-operation-recorded")):
        schema = API / "events" / (file + ".v1.json")
        event = wire.pop(name)
        cases(resolve(document(schema), schema), [event],
              [dict(event, payload=dict(event["payload"], secret="forbidden")), dict(event, producer="inventory")])
    seen = set()
    for key, body in wire.items():
        method, url, status = key.split()
        parts = url.split("?")[0].split("/")
        if parts[1] == "admin":
            parts[-2] = "{payment_no}"
        elif parts[-1] == "payments":
            parts[-2] = "{order_no}"
        else:
            parts[-1] = "{payment_no}"
        op = spec["paths"]["/".join(parts)][method.lower()]
        assert op["x-implemented-task"] == "TRD-004"
        schema = op["responses"][status]["content"]["application/json"]["schema"]
        cases(schema, [body], [dict(body, request_id=None)])
        seen.add((op["operationId"], status))
    assert {("createPayment", status) for status in ("200", "201", "202", "409")} <= seen
    assert {("listPayments", "200"), ("getPayment", "200"), ("triggerPayment", "200"),
            ("triggerPayment", "403"), ("triggerPayment", "202")} <= seen
    print("PASS: payment HTTP fixtures", len(wire), "and two Outbox events")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
