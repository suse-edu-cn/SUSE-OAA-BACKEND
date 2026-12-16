package config

import (
	"strings"

	"github.com/spf13/viper"
)

type Config struct {
	Mysql  Mysql
	Server Server
	Jwt    Jwt
	Redis  Redis
	Email  Email
	MiniO  MiniO
	Oidc   Oidc
}

type Mysql struct {
	Host                  string `mapstructure:"host"`
	Port                  string `mapstructure:"port"`
	Username              string `mapstructure:"username"`
	Password              string `mapstructure:"password"`
	Database              string `mapstructure:"database"`
	MaxOpenConns          int    `mapstructure:"max_open_conns"`
	MaxIdleConns          int    `mapstructure:"max_idle_conns"`
	ConnMaxLifetimeMinute int    `mapstructure:"conn_max_lifetime_minute"`
	ConnMaxIdleTimeMinute int    `mapstructure:"conn_max_idle_time_minute"`
}
type Server struct {
	Port               string   `mapstructure:"port"`
	Host               string   `mapstructure:"host"`
	Mode               string   `mapstructure:"mode"`
	TrustedProxies     []string `mapstructure:"trusted_proxies"`
	TrustedPlatform    string   `mapstructure:"trusted_platform"`
	CORSAllowedOrigins []string `mapstructure:"cors_allowed_origins"`
}

type Jwt struct {
	Secret       string `mapstructure:"secret"`
	ExpireMinute int    `mapstructure:"expire_minute"`
	RefreshTime  uint   `mapstructure:"refresh_time"`
}
type Redis struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	Password string `mapstructure:"password"`
	Database int    `mapstructure:"database"`
}

type Email struct {
	Host     string `mapstructure:"host"`
	Port     int    `mapstructure:"port"`
	User     string `mapstructure:"user"`
	Pass     string `mapstructure:"pass"`
	Expire   int    `mapstructure:"expire"`
	CoolDown int    `mapstructure:"cool_down"`
}

type MiniO struct {
	MinioEndpoint   string `mapstructure:"minio_endpoint"`
	PublicEndpoint  string `mapstructure:"public_endpoint"`
	MinioRegion     string `mapstructure:"minio_region"`
	MinioAccessKey  string `mapstructure:"minio_access_key"`
	MinioSecretKey  string `mapstructure:"minio_secret_key"`
	MinioUseSsl     bool   `mapstructure:"minio_use_ssl"`
	PublicUseSsl    bool   `mapstructure:"public_use_ssl"`
	MinioImgBucket  string `mapstructure:"minio_img_bucket"`
	MinioFileBucket string `mapstructure:"minio_file_bucket"`
	MaxFileSize     int64  `mapstructure:"max_file_size"`
	MaxImageSize    int64  `mapstructure:"max_image_size"`
	ExpireTime      int64  `mapstructure:"expire_time"`
}
type Oidc struct {
	Issuer         string `mapstructure:"issuer"`
	PrivateKeyPath string `mapstructure:"private_key_path"`
	KeyID          string `mapstructure:"key_id"`
}

func ConfigInit() Config {
	var config Config
	v := viper.New()

	v.SetConfigName("config")
	v.SetConfigType("yaml")
	v.AddConfigPath("./configs")
	v.AddConfigPath("../configs")
	v.AddConfigPath("../../configs")

	v.SetEnvPrefix("OAA")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	if err := v.ReadInConfig(); err != nil {
		panic(err)
	}
	if err := v.Unmarshal(&config); err != nil {
		panic(err)
	}
	return config
}
