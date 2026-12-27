package capacity

import (
	"testing"

	"go.uber.org/mock/gomock"
)

// Setup — harness для тестов с моками.
type Setup struct {
	*MockPolicy
	t    *testing.T
	ctrl *gomock.Controller
}

// MustSetup собирает gomock-контроллер и мок политики.
func MustSetup(t *testing.T) *Setup {
	ctrl := gomock.NewController(t)
	return &Setup{MockPolicy: NewMockPolicy(ctrl), t: t, ctrl: ctrl}
}
