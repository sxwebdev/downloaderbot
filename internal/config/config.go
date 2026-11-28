package config

import (
	"github.com/tkcrm/mx/launcher/ops"
	"github.com/tkcrm/mx/logger"
	"github.com/tkcrm/mx/transport/grpc_transport"
)

// Config ...
type Config struct {
	Log                 logger.Config
	Ops                 ops.Config
	Grpc                GrpcConfig
	TelegramBotApiToken string `yaml:"telegram_bot_api_token" validate:"required" secret:"true" usage:"use token for your telegram bot"`
	// EnabledProviders lists the media sources the bot serves; every other
	// supported source answers "provider <name> is disabled". Empty disables all.
	EnabledProviders []string `yaml:"enabled_providers" usage:"media providers to serve, e.g. instagram,tiktok,twitter; empty disables all"`
}

// GrpcConfig mirrors grpc_transport.Config field for field — same YAML keys
// and DOWNLOADERBOT_GRPC_* variables — except that the server is off unless
// enabled explicitly. mx defaults Enabled to true, and a `default:"true"` tag
// cannot be overridden from SetDefaults: xconfig applies tag defaults after it,
// to every zero value, and false is the zero value. Nothing in production uses
// the gRPC API.
type GrpcConfig struct {
	Enabled            bool   `default:"false" usage:"allows to enable grpc server" example:"false"`
	Addr               string `default:":9000" validate:"required,hostname_port" usage:"grpc server listen address" example:"localhost:9000"`
	Network            string `default:"tcp" required:"true" validate:"oneof=tcp udp" usage:"grpc server listen network: tpc/udp" example:"tcp"`
	ReflectEnabled     bool   `yaml:"reflect_enabled" default:"false" usage:"allows to enable grpc reflection service" example:"false"`
	HealthCheckEnabled bool   `yaml:"health_check_enabled" default:"false" usage:"allows to enable grpc health checker" example:"false"`
	LoggerEnabled      bool   `yaml:"logger_enabled" default:"false" usage:"allows to enable logger. available only for default grpc sevrer" example:"false"`
	RecoveryEnabled    bool   `yaml:"recovery_enabled" default:"false" usage:"allows to enable recovery from panics. available only for default grpc sevrer" example:"false"`
}

// Transport returns the config in mx's type.
func (c GrpcConfig) Transport() grpc_transport.Config {
	return grpc_transport.Config(c)
}
