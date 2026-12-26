"""Validate disposable real HTTP responses against the frozen user OpenAPI contract."""
import json
import sys
from pathlib import Path
from jsonschema import Draft202012Validator, RefResolver
from check_contracts import ROOT, FORMATS

def run():
    fixtures = json.loads(Path(sys.argv[1]).read_text(encoding="utf-8"))
    operations = {
        "Register": ("/api/v1/auth/register", "post", "201"),
        "Login": ("/api/v1/auth/login", "post", "200"),
        "Refresh": ("/api/v1/auth/refresh", "post", "200"),
        "Logout": ("/api/v1/auth/logout", "post", "200"),
        "Profile": ("/api/v1/users/me", "get", "200"),
        "Patch": ("/api/v1/users/me", "patch", "200"),
        "Failure": ("/api/v1/users/me", "get", "401"),
    }
    if len(sys.argv) == 3:
        base = "/api/v1/users/me/addresses"
        item = base + "/{address_id}"
        addresses = json.loads(Path(sys.argv[2]).read_text(encoding="utf-8"))
        fixtures.update({"Address" + key: value for key, value in addresses.items()})
        operations.update({
            "AddressEmpty": (base, "get", "200"),
            "AddressList": (base, "get", "200"),
            "AddressCreate": (base, "post", "201"),
            "AddressDetail": (item, "get", "200"),
            "AddressPatch": (item, "patch", "200"),
            "AddressDefault": (item + "/default", "put", "200"),
            "AddressDelete": (item, "delete", "200"),
            "AddressInvalid": (item, "patch", "400"),
            "AddressMissing": (item, "get", "404"),
            "AddressUnauthorized": (base, "get", "401"),
        })
    assert set(fixtures) == set(operations)
    path = ROOT / "api/openapi/public.yaml"
    spec = json.loads(path.read_text(encoding="utf-8"))
    for name, (route, method, status) in operations.items():
        schema = spec["paths"][route][method]["responses"][status]["content"]["application/json"]["schema"]
        validator = Draft202012Validator(schema, resolver=RefResolver(path.as_uri(), spec), format_checker=FORMATS)
        # Do not print ValidationError.instance: fixtures contain disposable real tokens.
        assert validator.is_valid(fixtures[name]), "HTTP response contract mismatch: " + name
    print(f"PASS: {len(fixtures)} real user HTTP responses satisfy frozen OpenAPI schemas")

if __name__ == "__main__":
    run()
