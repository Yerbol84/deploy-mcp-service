package runtime

import (
	"context"

	"github.com/aqplatform/iqdeploymcp/internal/ingress"
)

// SyncIngress перегенерирует Caddyfile из ledger и применяет его (IQD-MNT-001/007).
func (e *Engine) SyncIngress(ctx context.Context) error {
	return ingress.NewManager(e.D, e.L, e.DataDir).Ensure(ctx)
}

// EnsureMaintenancePage обновляет страницу техработ продукта из артефакта (fallback если нет).
func (e *Engine) EnsureMaintenancePage(ctx context.Context, product, image, artifactPath string) error {
	return ingress.NewManager(e.D, e.L, e.DataDir).EnsurePage(ctx, product, image, artifactPath)
}
