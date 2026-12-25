GO ?= go

.PHONY: build test test-race test-real vet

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
