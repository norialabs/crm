package main

import (
	"os"

	laravel "go.laravel.com"

	"app/bootstrap"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "health" {
		_ = os.Setenv("OTEL_SDK_DISABLED", "true")
	}

	laravel.Run(bootstrap.Options())
}
