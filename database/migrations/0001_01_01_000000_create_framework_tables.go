package migrations

import (
	"context"

	"go.laravel.com/cache"
	"go.laravel.com/queue"
)

func createFrameworkTables(ctx context.Context) error {
	if err := cache.CreateTables(ctx); err != nil {
		return err
	}

	return queue.CreateTables(ctx)
}
