package config

import (
	"strings"

	"github.com/spf13/viper"
)

type DecisionMakerConfig struct {
	Server  ServerConfig  `mapstructure:"server"`
	Logging LoggingConfig `mapstructure:"logging"`
	Token   TokenConfig   `mapstructure:"token"`
	MTLS    MTLSConfig    `mapstructure:"mtls"`
	Daemon  DaemonConfig  `mapstructure:"daemon"`
}

type DaemonConfig struct {
	Endpoint   string `mapstructure:"endpoint"`
	TimeoutSec int    `mapstructure:"timeout_sec"`
}

var (
	dmConfig *DecisionMakerConfig
)

func GetDMConfig() *ManageConfig {
	return managerCfg
}

func InitDMConfig(configName string, configPath string) (DecisionMakerConfig, error) {
	var cfg DecisionMakerConfig
	if configPath != "" {
		viper.AddConfigPath(configPath)
	}
	if configName == "" {
		configName = "dm_config"
	}
	viper.AddConfigPath(GetAbsPath("config"))
	viper.SetConfigName(configName)
	viper.SetConfigType("toml")
	viper.SetEnvPrefix("DM")
	viper.AutomaticEnv()
	viper.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	// Unmarshal reads an environment variable only for a key that viper knows,
	// so a config file without these keys would hide them.
	viper.SetDefault("token.manager_public_key_pem", "")
	viper.SetDefault("token.scheduler_public_key_pem", "")
	err := viper.ReadInConfig()
	if err != nil {
		return cfg, err
	}

	err = viper.Unmarshal(&cfg)
	if err != nil {
		return cfg, err
	}
	dmConfig = &cfg
	return cfg, nil
}

// TokenConfig holds the public keys that verify callers' tokens. Each is a PEM
// public key or certificate.
type TokenConfig struct {
	ManagerPublicKeyPem   SecretValue `mapstructure:"manager_public_key_pem"`
	SchedulerPublicKeyPem SecretValue `mapstructure:"scheduler_public_key_pem"`
}
