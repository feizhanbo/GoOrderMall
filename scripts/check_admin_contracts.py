import json,sys
from pathlib import Path
from jsonschema import Draft202012Validator,RefResolver
from check_contracts import ROOT,FORMATS
f=json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
p=ROOT/"api/openapi/public.yaml";spec=json.loads(p.read_text(encoding="utf-8"))
for name,route,method,status in [("Login","auth/login","post","200"),("Refresh","auth/refresh","post","200"),("Logout","auth/logout","post","200"),("Audit","audit-logs","get","200"),("Failure","audit-logs","get","401")]:
 schema=spec["paths"]["/admin/api/v1/"+route][method]["responses"][status]["content"]["application/json"]["schema"]
 assert Draft202012Validator(schema,resolver=RefResolver(p.as_uri(),spec),format_checker=FORMATS).is_valid(f[name]),name+" contract mismatch"
p=ROOT/"api/events/admin-operation-recorded.v1.json";schema=json.loads(p.read_text(encoding="utf-8"))
assert Draft202012Validator(schema,resolver=RefResolver(p.as_uri(),schema),format_checker=FORMATS).is_valid(f["Event"]),"event contract mismatch"
print("PASS: 5 real administrator HTTP responses and 1 audit event satisfy frozen schemas")
