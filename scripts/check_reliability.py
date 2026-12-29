"""Validate the actual REL-001 or REL-003 response bodies and audit envelope offline."""
from pathlib import Path
import json
import sys

from jsonschema import Draft202012Validator, FormatChecker
from check_trade_contracts import API, document, resolve

wire = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
spec_path = API / "openapi/reliability.yaml"
spec = resolve(document(spec_path), spec_path)
path = API / "events/admin-operation-recorded.v1.json"
audit = Draft202012Validator(resolve(document(path), path), format_checker=FormatChecker())
event = wire.pop("event")
audit.validate(event)
inspection = event["aggregate_type"] == "InspectionReview"
event["payload"]["after_data"]["payload"] = "must not leak"
if audit.is_valid(event):
    raise ValueError("unexpected task payload accepted")
for label, response in wire.items():
    kind = "Receipt" if "retry-" in label else "Page" if label.startswith("?") else "Task"
    if inspection:
        kind = "Recheck" if "recheck-" in label else "Issues" if label == "-200" else "IssueHistory"
    schema = spec["components"]["schemas"][kind + "Response"]
    Draft202012Validator(schema, format_checker=FormatChecker()).validate(response)
if len(wire) != (4 if inspection else 5):
    raise ValueError("expected list, detail, first acceptance and replay")
print(f"validated {len(wire)} HTTP responses and 1 audit event")
