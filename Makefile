GO ?= go
PYTHON ?= python3

.PHONY: build test test-race test-real test-python vet policy

build:
	$(GO) build ./...

vet:
	$(GO) vet ./...

test:
	$(GO) test ./...

test-race:
	$(GO) test -race ./...

# Реальный PostgreSQL-микротест: Docker должен быть запущен.
# Тест поднимает postgres:16-alpine, делает pgbench -i один раз и выполняет
# три измерительных прогона с per-transaction log (p95 считается по логу).
test-real:
	CAPACITY_DOCKER_TEST=1 $(GO) test ./pkg/capacity \
		-run FullModeReal -v -count=1 -timeout 25m

# Контракт политики: Info/Decide/Observe, холодный старт и онлайн-буфер.
test-python:
	cd ml_service && $(PYTHON) -m unittest -v test_policy_service

policy:
	$(PYTHON) ml_service/server_cql.py --port 50053
