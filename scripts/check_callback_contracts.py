"""Check TRD-005 API and broker captures offline."""
import json
import sys
from pathlib import Path

from check_trade_contracts import API, SPEC, cases, document, resolve


def main(file):
    wire = json.loads(file.read_text(encoding="utf8"))
    op = resolve(document(SPEC), SPEC)["paths"]["/callbacks/v1/payments/{channel}"]["post"]
    assert op["x-implemented-task"] == "TRD-005"
    state = wire.pop("state")
    assert state["status"] == "PAID" and state["paid_at"] < state["refund_deadline"]
    cases(resolve(document(SPEC)["components"]["schemas"]["State"], SPEC), [state], [dict(state, status="INVALID")])
    notice = wire.pop("notice")
    cases(op["requestBody"]["content"]["application/json"]["schema"], [notice],
          [dict(notice, status="UNKNOWN"), dict(notice, amount=0)])
    for kind, name in (("PaymentSucceeded", "payment-succeeded"), ("OrderPaid", "order-paid")):
        p = API / "events" / (name + ".v1.json")
        event = wire.pop(kind)
        assert event["payload"]["payment_no"] == notice["payment_no"]
        assert event["payload"]["order_no"] == notice["order_no"]
        cases(resolve(document(p), p), [event], [dict(event, payload={})])
    assert {"200", "400", "401", "404", "409", "503"} <= wire.keys()
    for code, response in wire.items():
        cases(op["responses"][code]["content"]["application/json"]["schema"],
              [response], [dict(response, code="bogus")])
    print("PASS: payment notice, six HTTP responses and both broker events")


if __name__ == "__main__":
    main(Path(sys.argv[1]))
