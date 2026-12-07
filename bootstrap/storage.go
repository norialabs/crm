package bootstrap

import (
	"go.laravel.com/config"
)

func configureStorage(cfg *config.Config, env *config.Env) {
	endpoint := env.String("R2_ENDPOINT", "")
	if endpoint == "" {
		return
	}

	creds := config.AWSCredentials{
		AccessKeyID:     env.String("R2_ACCESS_KEY_ID", ""),
		SecretAccessKey: env.String("R2_SECRET_ACCESS_KEY", ""),
	}

	if bucket := env.String("R2_PRIVATE_BUCKET", ""); bucket != "" {
		cfg.Filesystems.Disks["r2_private"] = config.S3Disk{
			Bucket:      bucket,
			Region:      "auto",
			Endpoint:    endpoint,
			PathStyle:   true,
			Credentials: creds,
		}
		cfg.Filesystems.Disks["private"] = config.ReadThroughDisk{
			Primary:  "r2_private",
			Fallback: "local",
		}
		cfg.Filesystems.Default = "private"
	}

	if bucket := env.String("R2_PUBLIC_BUCKET", ""); bucket != "" {
		cfg.Filesystems.Disks["r2_public"] = config.S3Disk{
			Bucket:      bucket,
			Region:      "auto",
			Endpoint:    endpoint,
			PathStyle:   true,
			URL:         env.String("R2_PUBLIC_URL", ""),
			Credentials: creds,
		}
		cfg.Filesystems.Disks["public"] = config.ReadThroughDisk{
			Primary:  "r2_public",
			Fallback: "local",
		}
	}
}
