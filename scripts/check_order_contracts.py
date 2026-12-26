"""Check real checkout responses and the persisted Outbox envelope."""
import json
import sys
from pathlib import Path

from check_trade_contracts import API, SPEC, cases, document, resolve


def main(path):
    wire = json.loads(path.read_text(encoding="utf8"))
    spec = resolve(document(SPEC), SPEC)
    event = wire.pop("OrderCreated")
    schema = API / "events/order-created.v1.json"
    cases(resolve(document(schema), schema), [event],
          [dict(event, payload=dict(event["payload"], payable_amount=0))])
    seen = set()
    codes = set()
    for key, body in wire.items():
        method, path, status, code = key.split()
        parts = path.split("?")[0].split("/")
        if parts[0] == "orders" and len(parts) > 1:
            parts[1] = "{order_no}"
        op = spec["paths"]["/api/v1/" + "/".join(parts)][method.lower()]
        assert op["x-implemented-task"] == "TRD-003"
        schema = op["responses"][status]["content"]["application/json"]["schema"]
        cases(schema, [body], [dict(body, request_id=None)])
        assert body["code"] == code
        codes.add((status, code))
        seen.add(op["operationId"])
    assert len(seen) == 5
    expected = {("201", "OK"), ("202", "OK"), ("403", "RISK_REJECTED"),
                ("409", "PRICE_INCREASED"), ("409", "INVENTORY_INSUFFICIENT"),
                ("409", "IDEMPOTENCY_CONFLICT"), ("409", "QUOTE_USED"),
                ("429", "RATE_LIMITED"), ("503", "SERVICE_UNAVAILABLE")}
    assert expected <= codes, expected - codes
    print("PASS: checkout HTTP fixtures", len(wire), "and OrderCreated")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
