package testbench

import (
	"context"
	"fmt"

	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

// startPgbenchClient запускает отдельный клиентский контейнер вне cgroup БД.
func startPgbenchClient(ctx context.Context, db *postgres.PostgresContainer, cfg Config) (testcontainers.Container, error) {
	image := cfg.Image
	if image == "" {
		image = defaultPostgresImage
	}
	client, err := testcontainers.GenericContainer(ctx, testcontainers.GenericContainerRequest{
		ContainerRequest: testcontainers.ContainerRequest{
			Image:      image,
			Entrypoint: []string{"sh"},
			Cmd:        []string{"-c", "sleep 86400"},
			Env: map[string]string{
				"PGPASSWORD": cfg.Password,
			},
			HostConfigModifier: func(hc *container.HostConfig) {
				hc.NetworkMode = container.NetworkMode("container:" + db.GetContainerID())
			},
		},
		Started: true,
	})
	if err != nil {
		return nil, fmt.Errorf("start pgbench client: %w", err)
	}
	return client, nil
}
