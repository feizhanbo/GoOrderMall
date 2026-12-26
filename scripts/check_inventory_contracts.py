"""Validate real TRD-002 HTTP and broker fixtures with offline JSON schemas."""
import json
import sys
from pathlib import Path

from check_trade_contracts import API, SPEC, cases, document, resolve


def main(path):
    wire = json.loads(path.read_text(encoding="utf8"))
    spec = resolve(document(SPEC), SPEC)
    for event, file in (("InventoryReservationReleased", "inventory-reservation-released"),
                        ("AdminOperationRecorded", "admin-operation-recorded")):
        schema_path = API / "events" / (file + ".v1.json")
        schema = resolve(document(schema_path), schema_path)
        sample = wire.pop(event)
        altered = dict(sample["payload"], secret="not allowed")
        cases(schema, [sample], [dict(sample, payload=altered), dict(sample, producer="product")])
    expected = {"stocks 401", "adjustments 401", "stocks 400", "stocks 200", "reservations 200",
                "adjustments 400", "adjustments 403", "adjustments 201", "adjustments 200",
                "adjustments 409", "adjustments 422", "adjustments 503",
                "reservations 400", "reservations 401"}
    assert expected <= wire.keys(), expected - wire.keys()
    for name, sample in wire.items():
        route, code = name.split()
        method = "post" if route == "adjustments" else "get"
        op = spec["paths"]["/admin/api/v1/inventory/" + route][method]
        assert op["x-implemented-task"] == "TRD-002"
        schema = op["responses"][code]["content"]["application/json"]["schema"]
        cases(schema, [sample], [dict(sample, request_id=None)])
    print("PASS: inventory HTTP fixtures", len(wire), "and both broker events")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
