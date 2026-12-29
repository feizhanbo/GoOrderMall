"""Offline checks and optional SEC-002 integration fixtures."""
import re
import json
import sys
from pathlib import Path
from jsonschema import FormatChecker

from check_trade_contracts import API, TIME, Validator, cases, document, resolve


def load(path):
    return resolve(document(path), path)


def main():
    spec = load(API / "openapi/seckill.yaml")
    docs = API.parent / "docs"
    api_doc = next(docs.glob("OrderSys API*.md")).read_text(encoding="utf8")
    section = api_doc.split("## 11. 秒杀 API")[1].split("## 12. ")[0]
    routes = set(re.findall(r"(GET|POST|PATCH)\s+`(/[^`]+)`", section))
    found = set()
    ops = {}
    for path, methods in spec["paths"].items():
        for method, op in methods.items():
            found.add((method.upper(), path))
            ops[op["operationId"]] = op
            if "x-implemented-task" in op:
                assert op["x-implemented-task"] in ("SEC-002", "SEC-004", "SEC-005")
                if op["x-implemented-task"] == "SEC-004":
                    assert op["x-environments"] == ["test"]
            else:
                assert op["x-planned-task"] in ("SEC-004", "SEC-005")
            admin = path.startswith("/admin/")
            assert op["security"] == [{"AdminBearer" if admin else "UserBearer": []}]
            if admin:
                assert op["x-roles"] == ["SUPER_ADMIN"]
            params = op["parameters"]
            assert {v["name"] for v in params if v["in"] == "path"} == set(re.findall(r"{(.*?)}", path))
            assert {"400", "401", "403", "404", "503"} <= op["responses"].keys()
            if method != "get":
                assert any(x["name"] == "Idempotency-Key" and x["required"] for x in params)
                body = op["requestBody"]["content"]["application/json"]["schema"]
                assert not body["additionalProperties"]
                if admin:
                    assert "reason" in body["required"]
            for response in op["responses"].values():
                Validator.check_schema(response["content"]["application/json"]["schema"])
    assert len(ops) == 12 and routes == found, routes ^ found

    path = API / "schemas/seckill.json"
    defs = load(path)["$defs"]
    for definition in defs.values():
        Validator.check_schema(definition)
    results = []

    def test(schema, good, bad):
        results.append(cases(schema, good, bad))

    job = dict(activity_id="1", version="4")
    test(defs["ActivityJob"], [job], [dict(job, version="0"), dict(job, price=1), {}])
    implemented = {k for k, op in ops.items() if op.get("x-implemented-task") == "SEC-002"}
    assert len(implemented) == 8
    if len(sys.argv) > 1:
        wire = json.loads(Path(sys.argv[1]).read_text(encoding="utf8"))
        audit = load(API / "events/admin-operation-recorded.v1.json")
        seen = set()
        for name, value in wire.items():
            operation, status = name.split(":")
            if operation == "event":
                schema = audit
                altered = dict(value["payload"], after_data={"version": "1", "secret": "bad"})
                test(schema, [value], [dict(value, producer="order"), dict(value, payload=altered)])
            elif operation == "job":
                schema = defs["ActivityJob"]
            else:
                seen.add(operation)
                schema = ops[operation]["responses"][status]["content"]["application/json"]["schema"]
            Validator(schema, format_checker=FormatChecker()).validate(value)
        assert seen == implemented and {"job:0", "job:1", "event:0"} <= wire.keys()
        print(len(wire), "wire fixtures")

    admission = {k for k, op in ops.items() if op.get("x-implemented-task") == "SEC-004"}
    assert admission == {"submitSeckill", "getSeckillResult"}
    if len(sys.argv) > 2:
        wire = json.loads(Path(sys.argv[2]).read_text(encoding="utf8"))
        queued = set()
        for name, value in wire.items():
            op, status = name.split(":")
            if op == "queue":
                schema = load(API / "events/seckill-request-accepted.v1.json")
                assert value["aggregate_id"] == value["payload"]["request_no"]
                assert value["aggregate_id"] not in queued
                queued.add(value["aggregate_id"])
            else:
                assert op in admission
                schema = ops[op]["responses"][status]["content"]["application/json"]["schema"]
            Validator(schema, format_checker=FormatChecker()).validate(value)
        assert wire["submitSeckill:202"]["data"]["request_no"] in queued
        assert wire["getSeckillResult:200"]["data"]["request_no"] in queued
        print(len(wire), "admission fixtures")

    if len(sys.argv) > 3:
        replay = json.loads(Path(sys.argv[3]).read_text(encoding="utf8"))
        for name, schema in (("command", defs["CreateOrderCommand"]), ("result", defs["Result"]),
                             ("event", load(API / "events/seckill-order-created.v1.json"))):
            Validator(schema, format_checker=FormatChecker()).validate(replay[name])
        command, result, event = replay["command"], replay["result"], replay["event"]
        payload = event["payload"]
        assert command["request_no"] == result["request_no"] == event["aggregate_id"] == payload["request_no"]
        assert result["order_no"] == payload["order_no"]
        assert payload["amount"] == command["quantity"] * command["unit_price"]
        print("SEC-007 command, result and event validated")

    if len(sys.argv) > 4:
        reports = json.loads(Path(sys.argv[4]).read_text(encoding="utf8"))
        assert set(reports) == {"Metrics", "Requests"}
        for name, value in reports.items():
            Validator(defs[name], format_checker=FormatChecker()).validate(value)
        print("SEC-005 metrics and request page validated")

    submit = dict(sku_id="30001", address_id="90001", quantity=1, session_version="3")
    test(defs["Submit"], [submit, dict(submit, quantity=999)],
         [dict(submit, **x) for x in (dict(quantity=0), dict(quantity=1000), dict(user_id="1"),
          dict(unit_price=1), dict(sku_id=1), dict(session_version="0"))] +
         [{k: v for k, v in submit.items() if k != key} for key in submit])
    accepted = dict(request_no="SKR1", status="ACCEPTED", message="queued")
    result = dict(request_no="SKR1", status="ACCEPTED", order_no=None, failure_code=None,
                  failure_message=None, updated_at=TIME)
    order = dict(result, status="ORDER_CREATED", order_no="O1")
    fail = dict(result, status="FAILED", failure_code="QUOTA", failure_message="sold out")
    test(defs["Result"], [result, dict(result, status="PROCESSING"), order, fail,
                          dict(fail, status="COMPENSATED")],
         [dict(order, order_no=None), dict(result, order_no="O1"), dict(result, status="FAILED"),
          dict(result, status="PREPARED"), dict(fail, order_no="O1")])
    envelope = dict(code="OK", message="ok", request_id="r", timestamp=TIME)
    for name, status, good, bad in [("submitSeckill", "202", accepted, order),
                                    ("submitSeckill", "200", order, accepted),
                                    ("getSeckillResult", "200", order, accepted)]:
        schema = ops[name]["responses"][status]["content"]["application/json"]["schema"]
        test(schema, [dict(envelope, data=good)], [dict(envelope, data=bad)])
    common = dict(request_no="SKR1", user_id="1", session_id="2", sku_id="30001", quantity=1)
    command = dict(common, session_version="3", unit_price=100, currency="CNY", accepted_at=TIME,
                   address_snapshot=dict(address_id="90001", recipient_name="fixture", phone="test",
                                         province="p", city="c", district="d", detail="x", postal_code=None),
                   sku_snapshot=dict(product_id="5", sku_id="30001", product_name="p", sku_name="s", attributes={}))
    test(defs["CreateOrderCommand"], [command], [dict(command, unit_price=0), dict(command, currency="USD"),
                                                 dict(command, address_snapshot=None)])
    for file, kind, payload in [
        ("seckill-request-accepted", "SeckillRequestAccepted",
         dict(common, epoch="1", session_version="3", snapshot_digest="a" * 64)),
        ("seckill-order-created", "SeckillOrderCreated",
         dict(common, order_no="O1", reservation_no="R1", amount=100, currency="CNY", payment_deadline=TIME))
    ]:
        event = dict(event_id="00000000-0000-4000-8000-000000000001", event_type=kind,
                     event_version=1, occurred_at=TIME, producer="seckill", trace_id="t",
                     aggregate_type="SeckillRequest", aggregate_id="SKR1", payload=payload)
        schema = load(API / ("events/" + file + ".v1.json"))
        Validator.check_schema(schema)
        test(schema, [event], [dict(event, event_version=2), dict(event, trace_id=""),
             dict(event, producer="order"), dict(event, payload=dict(payload, address_snapshot={}))] +
             [dict(event, payload={k: v for k, v in payload.items() if k != key}) for key in payload])
    ddl = next(docs.glob("OrderSys 数据*.md")).read_text(encoding="utf8")
    request = ddl.split("CREATE TABLE seckill_request (")[1].split(") ENGINE")[0]
    assert "uk_user_request (user_id, session_id, request_key)" in request
    for col in set(submit) | {"request_no", "request_digest", "address_snapshot", "sku_snapshot",
                              "unit_price", "currency_code", "event_id", "epoch", "order_no", "trace_id"}:
        assert re.search(r"(?m)^  " + col + r"\s", request), col
    print(len(ops), "operations, valid/invalid cases", tuple(map(sum, zip(*results))))


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("Assertions required")
    main()
