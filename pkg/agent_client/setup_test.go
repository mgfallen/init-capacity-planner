package agent_client

import (
	"testing"

	"go.uber.org/mock/gomock"
)

// Setup — harness для тестов gRPC-клиента.
type Setup struct {
	*MockCapacityPolicyClient
	t      *testing.T
	ctrl   *gomock.Controller
	client *GRPCClient
}

// MustSetup собирает gomock-контроллер и клиент с мок-стабом.
func MustSetup(t *testing.T) *Setup {
	ctrl := gomock.NewController(t)
	stub := NewMockCapacityPolicyClient(ctrl)
	return &Setup{
		MockCapacityPolicyClient: stub,
		t:                        t,
		ctrl:                     ctrl,
		client:                   &GRPCClient{stub: stub},
	}
}
