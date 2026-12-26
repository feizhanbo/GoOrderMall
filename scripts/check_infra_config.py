"""Structural checks only: does not claim Compose/Actions execution."""
from pathlib import Path
import yaml

root = Path(__file__).resolve().parents[1]
compose = yaml.safe_load((root / 'deployments/docker-compose.yml').read_text(encoding='utf-8'))
workflow = yaml.safe_load((root / '.github/workflows/verify.yml').read_text(encoding='utf-8'))
assert set(compose['services']) == {'mysql', 'redis', 'rabbitmq'}
job = workflow['jobs']['verify']
for service, version in [('mysql', 'mysql:8.0.12'), ('redis', 'redis:5.0.14'), ('rabbitmq', 'rabbitmq:3.7.15-management')]:
    assert compose['services'][service]['image'] == version
    assert job['services'][service]['image'] == version
    assert all(port.startswith('127.0.0.1:') for port in compose['services'][service]['ports'])
steps = job['steps']
assert any(s.get('with', {}).get('go-version') == '1.20.4' for s in steps)
commands = '\n'.join(s.get('run', '') for s in steps)
for required in ['go test ./...', 'go vet ./...', 'go build ./cmd/...', 'go test -race', '-tags integration', 'check_contracts.py']:
    assert required in commands, required
print('PASS: Compose and workflow structural/version checks; runtime not exercised')
