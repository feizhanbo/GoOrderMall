"""PNT-001 review examples, not production pricing."""
from pathlib import Path
import json
import yaml
from jsonschema import Draft202012Validator

root = Path(__file__).resolve().parents[1]
spec = yaml.safe_load((root / 'api/openapi/point.yaml').read_text(encoding='utf8'))
assert len(spec['paths']) == 2
for path in [root / 'api/schemas/point.json', *(root / 'api/events').glob('point-*.json')]:
    Draft202012Validator.check_schema(json.loads(path.read_text(encoding='utf8')))


def allocate(prices, points):
    # Input sorted by SKU ID and unit index.
    total = sum(prices)
    caps = [p // 100 for p in prices]
    if not 0 <= points <= min(total // 500, sum(caps)):
        return None
    shares = [divmod(points * p, total or 1) for p in prices]
    used = [q for q, _ in shares]
    while sum(used) < points:
        for i in sorted(range(len(prices)), key=lambda j: -shares[j][1]):
            if used[i] < caps[i] and sum(used) < points:
                used[i] += 1
    return [(p - 100 * u, u) for p, u in zip(prices, used)]


assert allocate([499], 1) is None
assert allocate([500], 1) == [(400, 1)]
assert allocate([50] * 10, 1) is None
assert allocate([250, 250], 1) == [(150, 1), (250, 0)]
assert allocate([301, 699], 2) == [(201, 1), (599, 1)]
assert allocate([99] * 9 + [109], 1)[-1] == (9, 1)
assert (60 + 50) // 100 == 1 and (60 + 50 - 50) // 100 == 0
assert [sum(x // 100 >= t for t in (0, 1000, 5000, 10000))
        for x in (0, 99999, 100000, 500000, 1000000)] == [1, 1, 2, 3, 4]
print('PNT-001 examples and schemas OK')

# Verify the new event branches through the same offline resolver as the other contracts.
from check_contracts import validator
levels = yaml.safe_load((root / 'api/openapi/level.yaml').read_text(encoding='utf8'))
assert len(levels['paths']) == 3
rules = [dict(level_code=code, level_name=code, min_contribution_points=minimum, weight=index)
         for index, (code, minimum) in enumerate(zip(
             ['BASIC', 'SILVER', 'GOLD', 'PLATINUM'], [0, 1000, 5000, 10000]), 1)]
publish = validator("api/schemas/level.json", "Publish")
v = dict(expected_version="1", reason="review", rules=rules)
publish.validate(v)
assert not publish.is_valid(dict(v, rules=rules[:3]))
event = dict(event_id="12345678-1234-1234-1234-123456789abc", event_version=1,
             occurred_at="2026-12-29T10:00:00.000Z", trace_id="test", producer="level",
             aggregate_id="2", aggregate_type="LevelRuleVersion", event_type="AdminOperationRecorded",
             payload=dict(operator_type="ADMIN", operator_id="1", module="level",
                          action="level.publish", target_type="LevelRuleVersion", target_id="2",
                          reason="review", request_id="test", before_data=None, after_data={"version":"2"}))
audit = validator("api/events/admin-operation-recorded.v1.json")
audit.validate(event)
assert not audit.is_valid(dict(event, producer="order"))
changed = validator("api/events/level-changed.v1.json")
changed.validate(dict(event, aggregate_type="UserLevel", event_type="LevelChanged",
                      payload=dict(user_id="2", from_level_code="BASIC", to_level_code="SILVER",
                                   version="2", contribution_amount=100000)))
print("PNT-005 contracts OK")
