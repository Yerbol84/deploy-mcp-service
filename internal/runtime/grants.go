package runtime

import (
	"context"
	"errors"
	"strings"

	"github.com/aqplatform/iqdeploymcp/internal/grants"
	"github.com/aqplatform/iqdeploymcp/internal/ledger"
	"github.com/aqplatform/iqdeploymcp/internal/manifest"
)

// ErrGrantRequired — манифест требует домен/сетевую зависимость без гранта admin (IQD-NET-007).
var ErrGrantRequired = errors.New("GRANT_REQUIRED")

// GrantRequiredError перечисляет отсутствующие гранты.
type GrantRequiredError struct {
	Missing []string
}

func (e *GrantRequiredError) Error() string {
	return "GRANT_REQUIRED: нет грантов: " + strings.Join(e.Missing, "; ")
}

// Unwrap позволяет errors.Is(err, ErrGrantRequired).
func (e *GrantRequiredError) Unwrap() error { return ErrGrantRequired }

// MissingGrants проверяет гранты для манифеста по ledger.
func MissingGrants(ctx context.Context, l *ledger.Ledger, m manifest.Manifest) ([]string, error) {
	return grants.Missing(ctx, l, m)
}

// CheckGrants возвращает GrantRequiredError, если для манифеста не хватает грантов.
func (e *Engine) CheckGrants(ctx context.Context, m manifest.Manifest) error {
	missing, err := grants.Missing(ctx, e.L, m)
	if err != nil {
		return err
	}
	if len(missing) > 0 {
		return &GrantRequiredError{Missing: missing}
	}
	return nil
}
