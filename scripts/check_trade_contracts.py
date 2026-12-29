"""TRD-001 offline contract tests. No application or network calls."""
import json
import re
from functools import lru_cache
from pathlib import Path

import yaml
from jsonschema import Draft202012Validator as Validator, FormatChecker

ROOT = Path(__file__).resolve().parents[1]
API = ROOT / "api"
SPEC = API / "openapi/trade.yaml"
TIME = "2026-11-10T10:00:00.000Z"


@lru_cache(None)
def document(path):
    assert path.is_relative_to(API), path
    text = path.read_text(encoding="utf8")
    return yaml.safe_load(text) if path.suffix == ".yaml" else json.loads(text)


def resolve(node, path):
    """Expand this acyclic contract set offline, including file-relative anchors."""
    if isinstance(node, list):
        return [resolve(v, path) for v in node]
    if not isinstance(node, dict):
        return node
    if "$ref" in node:
        assert len(node) == 1, node
        file, _, pointer = node["$ref"].partition("#")
        target = (path.parent / file).resolve() if file else path
        value = document(target)
        for token in pointer.split("/")[1:]:
            value = value[token.replace("~1", "/").replace("~0", "~")]
        return resolve(value, target)
    return {k: resolve(v, path) for k, v in node.items()}


def cases(schema, good, bad):
    v = Validator(schema, format_checker=FormatChecker())
    for data in good:
        v.validate(data)
    for data in bad:
        assert not v.is_valid(data), data
    return len(good), len(bad)


def events():
    order = dict(order_no="O1", user_id="1", currency="CNY", reservation_no="R1")
    trade = dict(order_no="O1", payment_no="P1", currency="CNY", channel_trade_no="T1")
    fixtures = {
        "OrderCreated": dict(order, payable_amount=120, payment_deadline=TIME),
        "OrderPaid": dict(order, paid_amount=120, paid_at=TIME, payment_no="P1"),
        "OrderCloseRequested": dict(order, close_reason="TIMEOUT"),
        "OrderClosed": dict(order, close_reason="TIMEOUT", closed_at=TIME),
        "PaymentSucceeded": dict(trade, amount=120, paid_at=TIME),
        "RefundSucceeded": dict(trade, refund_no="F1", refund_kind="USER",
                                refund_amount=120, succeeded_at=TIME),
    }
    negative = 0
    for name, payload in fixtures.items():
        path = API / "events" / (re.sub(r"([a-z])([A-Z])", r"\1-\2", name).lower() + ".v1.json")
        schema = resolve(document(path), path)
        Validator.check_schema(schema)
        kind = next(k for k in ("Order", "Payment", "Refund") if name.startswith(k))
        event = dict(event_type=name, event_id="12345678-1234-1234-1234-123456789abc",
                     producer="order" if kind == "Order" else "payment", event_version=1,
                     occurred_at=TIME, aggregate_type=kind, trace_id="test",
                     aggregate_id=payload[kind.lower()+"_no"], payload=payload)
        bad = [dict(event, event_type="Other"), dict(event, producer="wrong"),
               dict(event, event_version=2), dict(event, occurred_at="yesterday"),
               dict(event, payload=dict(payload, currency="USD")),
               dict(event, payload=dict(payload, address="private"))]
        bad.extend(dict(event, payload={k: v for k, v in payload.items() if k != key})
                   for key in payload)
        negative += cases(schema, [event], bad)[1]
    return len(fixtures), negative


def operations(spec):
    assert spec["openapi"] == "3.1.0"
    names = set()
    paths = spec["paths"]
    assert not set(paths).intersection(document(API/"openapi/public.yaml")["paths"])
    for path, methods in paths.items():
        assert not path.endswith("/close")
        for method, op in methods.items():
            assert op["operationId"] not in names
            names.add(op["operationId"])
            admin = path.startswith("/admin/")
            callback = path.startswith("/callbacks/")
            auth = "AdminBearer" if admin else "MockSignature" if callback else "UserBearer"
            assert op["security"] == [{auth: []}]
            assert auth in spec["components"]["securitySchemes"]
            if admin:
                role = "SUPER_ADMIN"
                if "/inventory/" in path:
                    role = "inventory.read" if method == "get" else "inventory.adjust"
                assert op["x-permission"] == role
            params = {(p["in"], p["name"]) for p in op["parameters"] if p["required"]}
            assert {n for s, n in params if s == "path"} == set(re.findall(r"{(\w+)}", path))
            if method == "post":
                if not callback and not path.endswith(("/adjustments", "/checkout-preview")):
                    assert ("header", "Idempotency-Key") in params
                assert "application/json" in op["requestBody"]["content"]
            assert {"400", "401", "403", "404", "409", "422"} <= op["responses"].keys()
            assert any(code.startswith("2") for code in op["responses"])
            for response in op["responses"].values():
                assert response["description"]
                assert "schema" in response["content"]["application/json"]
                Validator.check_schema(response["content"]["application/json"]["schema"])
            for parameter in op["parameters"]:
                Validator.check_schema(parameter["schema"])
            if "requestBody" in op:
                Validator.check_schema(op["requestBody"]["content"]["application/json"]["schema"])
    assert len(names) == 27, names
    return len(names)


def http_cases(spec):
    schemas = spec["components"]["schemas"]
    for schema in schemas.values():
        Validator.check_schema(schema)
    api_doc = next((ROOT/"docs").glob("OrderSys API*.md")).read_text(encoding="utf8")
    excerpt = api_doc.split("结算预览请求：", 1)[1].split("## 11.", 1)[0]
    examples = re.findall(r"\x60{3} *json\s+(.*?)\x60{3}", excerpt, re.S)
    assert len(examples) == 7, examples
    data = [json.loads(example) for example in examples]
    for key, example in zip("Preview Submit Summary Pay Payment Apply Apply".split(), data):
        Validator(schemas[key], format_checker=FormatChecker()).validate(example)
    preview, submit, summary, pay, payment, partial, full = data
    item = partial["items"][0]
    reject = dict(reject_reason_code="OTHER", reject_reason="请核对商品")
    refund = dict(order_no="O", payment_no="P", refund_no="F", refund_kind="USER",
                  refund_type="PARTIAL", items=[dict(item, amount=100)], reason="退一件",
                  status="REJECTED", amount=100, currency="CNY", created_at=TIME, **reject)
    stock = dict(warehouse_code="DEFAULT", sku_id="3", delta=1)
    adj = dict(adjustment_no="A", reason="初始化", items=[stock])
    notice = dict(order_no="O", payment_no="P", channel_trade_no="T", amount=100,
                  channel_event_id="E", environment="test", app_id="app", currency="CNY", merchant_no="M",
                  status="SUCCEEDED", occurred_at=TIME)
    cart = dict(address_id="1", cart_item_ids=["C1"])
    line = preview["items"][0]
    test = {
        "Preview": ([cart], [dict(cart, cart_item_ids=["1", "1"]), dict(preview, **cart),
                            dict(preview, items=[]), dict(preview, points_to_use=-1),
                            dict(preview, items=[dict(line, quantity=1000)]),
                            dict(preview, items=[dict(line, sku_id=str(i)) for i in range(201)])]),
        "Submit": ([dict(submit, items=[dict(line, quantity=999)])],
                   [dict(submit, quote_id=""), dict(submit, coupon_id="x"),
                    dict(submit, amount=2), dict(submit, items=[line, line])]),
        "Summary": ([summary], [dict(summary, freight_amount=1), dict(summary, payable_amount=0),
                                dict(summary, payable_amount=2**64), dict(summary, currency="USD")]),
        "Pay": ([pay], [dict(pay, scenario="SUCCESS"), dict(pay, channel="OTHER")]),
        "Apply": ([full, partial], [dict(full, items=[]), dict(full, amount=1), dict(partial, items=[]),
                                  dict(partial, items=[item, item]), dict(partial, items=[dict(item, quantity=0)])]),
        "Adjustment": ([adj], [dict(adj, items=[dict(stock, delta=0)]), dict(adj, reason=" ")]),
        "Reject": ([reject], [dict(reject, reject_reason=" "), dict(reject, reject_reason_code="BAD")]),
        "Refund": ([refund], [dict(refund, internal_remark="private"), dict(refund, reject_reason="")]),
        "PaymentNotice": ([notice], [dict(notice, environment="prod"), dict(notice, amount=-1)]),
        "RefundNotice": ([dict(notice, refund_no="F", channel_refund_no="RF")], [notice]),
        "Scenario": ([dict(scenario="DROP", reason="test")], [dict(scenario="DELAY", reason="test")]),
    }
    counts = [cases(schemas[key], *pair) for key, pair in test.items()]
    responses = spec["paths"]["/api/v1/orders"]["post"]["responses"]
    success = dict(code="OK", message="ok", data=summary, timestamp=TIME, request_id="req")
    conflict = dict(code="PRICE_INCREASED", message="confirm", request_id="req", timestamp=TIME,
                    details=dict(quote=dict(quote_id="Q2", expires_at=TIME, goods_amount=200,
                                            payable_amount=200, currency="CNY", discount_amount=0,
                                            freight_amount=0, points_deduct_amount=0,
                                            items=[dict(line, unit_price=100, goods_amount=200)])))
    for code, good, bad in [
        ("201", success, dict(success, data={})),
        ("409", conflict, dict(conflict, details={})),
    ]:
        counts.append(cases(responses[code]["content"]["application/json"]["schema"], [good], [bad]))
    return len(data) + sum(x for x, _ in counts), sum(y for _, y in counts)


def field_mapping(spec):
    docs = ROOT / "docs"
    database = next(docs.glob("OrderSys 数据*.md")).read_text(encoding="utf8")
    api = next(docs.glob("OrderSys API*.md")).read_text(encoding="utf8")
    for link in re.findall(r"\]\((\.\./api/[^)]+)\)", api.split("## TRD-001")[1]):
        assert (docs / link).is_file(), link
    fields = spec["components"]["schemas"]
    count = 0
    for table, name, aliases, derived in [
        ("order_main", "Summary", {"currency": "currency_code"}, {"refund_status","points_pending"}),
        ("order_item", "Line", {}, set()),
        ("inventory_stock", "Stock", {}, set()),
        ("payment_order", "Payment", {"currency": "currency_code", "expires_at": "expire_at"},
         {"payment_payload"}),
        ("payment_refund", "Refund", {"amount": "refund_amount", "currency": "currency_code"},
         {"items", "refund_type", "failure_code", "reapply_until", "reject_reason_code", "reject_reason",
          "payment_no","points_returned","points_pending"}),
    ]:
        ddl = database.split("CREATE TABLE " + table + " (")[1].split(") ENGINE")[0]
        for key in fields[name]["properties"].keys() - derived:
            column = aliases.get(key, key)
            assert re.search(r"(?m)^  " + column + r"\s", ddl), (table, key)
            count += 1
    return count


if __name__ == "__main__":
    if not __debug__:
        raise RuntimeError("Assertions must be enabled")
    spec = resolve(document(SPEC), SPEC)
    print("Operations:", operations(spec))
    print("HTTP valid/invalid:", http_cases(spec))
    print("Events valid/invalid:", events())
    print("Direct HTTP-to-DDL mappings:", field_mapping(spec))
