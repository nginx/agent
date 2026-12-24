/**
 * Copyright (c) F5, Inc.
 *
 * This source code is licensed under the Apache License, Version 2.0 license found in the
 * LICENSE file in the root directory of this source tree.
 */

package config

import (
	"bufio"
	"bytes"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"time"

	agent_config "github.com/nginx/agent/sdk/v2/agent/config"
	"github.com/nginx/agent/sdk/v2/tlsutil"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	flag "github.com/spf13/pflag"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

const (
	dynamicConfigUsageComment = `# Dynamic configuration file for NGINX Agent.
#
# The purpose of this file is to track agent configuration
# values that can be dynamically changed via the API and the agent install script.
# You may edit this file, but API calls that modify the tags on this system will
# overwrite the tag values in this file.
#
# The agent configuration values that API calls can modify are as follows:
#    - tags
#
# The agent configuration values that the agent install script can modify are as follows:
#    - instance_group

`
)

var (
	Viper       = viper.NewWithOptions(viper.KeyDelimiter(agent_config.KeyDelimiter))
	MigratedEnv = false
	cfgMu       = sync.Mutex{}
)

func SetVersion(version, commit string) {
	ROOT_COMMAND.Version = version + "-" + commit
	Viper.Set(VersionKey, version)
}

func Execute() error {
	ROOT_COMMAND.AddCommand(COMPLETION_COMMAND)
	return ROOT_COMMAND.Execute()
}

func InitFlags(version, commit string) {
	SetVersion(version, commit)
	SetDefaults()
	RegisterFlags()
}

func InitConfigurationFiles() {
	dynamicConfFilePath := Viper.GetString(DynamicConfigPathKey)
	if dynamicConfFilePath == "" {
		dynamicConfFilePath = getDefaultDynamicConfPath()
	}

	configPath, err := RegisterConfigFile(dynamicConfFilePath, ConfigFileName, ConfigFilePaths()...)
	if err != nil {
		log.Fatalf("Failed to load configuration file: %v", err)
	}
	log.Debugf("Configuration file loaded %v", configPath)
	Viper.Set(ConfigPathKey, configPath)
}

func SetDefaults() {
	// CLOUDACCOUNTID DEFAULT
	Viper.SetDefault(CloudAccountIdKey, Defaults.CloudAccountID)

	// SERVER DEFAULTS
	Viper.SetDefault(ServerMetrics, Defaults.Server.Metrics)
	Viper.SetDefault(ServerCommand, Defaults.Server.Command)
	Viper.SetDefault(BackoffInitialInterval, Defaults.Server.Backoff.InitialInterval)
	Viper.SetDefault(BackoffMaxElapsedTime, Defaults.Server.Backoff.MaxElapsedTime)
	Viper.SetDefault(BackoffMaxInterval, Defaults.Server.Backoff.MaxInterval)
	Viper.SetDefault(BackoffMultiplier, Defaults.Server.Backoff.Multiplier)
	Viper.SetDefault(BackoffRandomizationFactor, Defaults.Server.Backoff.RandomizationFactor)

	Viper.SetDefault(BackoffMetricsInitialInterval, Defaults.AgentMetrics.Backoff.InitialInterval)
	Viper.SetDefault(BackoffMetricsMaxElapsedTime, Defaults.AgentMetrics.Backoff.MaxElapsedTime)
	Viper.SetDefault(BackoffMetricsMaxInterval, Defaults.AgentMetrics.Backoff.MaxInterval)
	Viper.SetDefault(BackoffMetricsMultiplier, Defaults.AgentMetrics.Backoff.Multiplier)
	Viper.SetDefault(BackoffMetricsRandomizationFactor, Defaults.AgentMetrics.Backoff.RandomizationFactor)

	// DATAPLANE DEFAULTS
	Viper.SetDefault(DataplaneStatusPoll, Defaults.Dataplane.Status.PollInterval)

	// METRICS DEFAULTS
	Viper.SetDefault(MetricsBulkSize, Defaults.AgentMetrics.BulkSize)
	Viper.SetDefault(MetricsReportInterval, Defaults.AgentMetrics.ReportInterval)
	Viper.SetDefault(MetricsCollectionInterval, Defaults.AgentMetrics.CollectionInterval)

	// NGINX DEFAULTS
	Viper.SetDefault(NginxClientVersion, Defaults.Nginx.NginxClientVersion)
	Viper.SetDefault(NginxConfigReloadMonitoringPeriod, Defaults.Nginx.ConfigReloadMonitoringPeriod)

	// NGINX AGENT DEFAULTS
	Viper.SetDefault(DynamicConfigPathKey, Defaults.DynamicConfigPath)
	Viper.SetDefault(QueueSizeKey, Defaults.QueueSize)
}

func setFlagDeprecated(name string, usageMessage string) {
	err := ROOT_COMMAND.Flags().MarkDeprecated(name, usageMessage)
	if err != nil {
		log.Warnf("Error occurred deprecating flag %s: %v", name, err)
	}
}

func deprecateFlags() {
	setFlagDeprecated("advanced-metrics-socket-path", "DEPRECATED. No replacement command.")
	setFlagDeprecated("advanced-metrics-aggregation-period", "DEPRECATED. No replacement command.")
	setFlagDeprecated("advanced-metrics-publishing-period", "DEPRECATED. No replacement command.")
	setFlagDeprecated("advanced-metrics-table-sizes-limits-priority-table-max-size", "DEPRECATED. No replacement command.")
	setFlagDeprecated("advanced-metrics-table-sizes-limits-priority-table-threshold", "DEPRECATED. No replacement command.")
	setFlagDeprecated("advanced-metrics-table-sizes-limits-staging-table-max-size", "DEPRECATED. No replacement command.")
	setFlagDeprecated("advanced-metrics-table-sizes-limits-staging-table-threshold", "DEPRECATED. No replacement command.")
	setFlagDeprecated("nginx-app-protect-report-interval", "DEPRECATED. No replacement command.")
	setFlagDeprecated("nginx-app-protect-precompiled-publication", "DEPRECATED. No replacement command.")
	setFlagDeprecated("nap-monitoring-collector-buffer-size", "DEPRECATED. No replacement command.")
	setFlagDeprecated("nap-monitoring-processor-buffer-size", "DEPRECATED. No replacement command.")
	setFlagDeprecated("nap-monitoring-syslog-ip", "DEPRECATED. No replacement command.")
	setFlagDeprecated("nap-monitoring-syslog-port", "DEPRECATED. No replacement command.")
	setFlagDeprecated("metrics-bulk-size", "DEPRECATED. Use metrics backoff maxElapsedTime instead to set a time period where no successful connection, after time elapsed start dropping oldest metrics from the buffer.")
}

func RegisterFlags() {
	Viper.SetEnvPrefix(EnvPrefix)
	Viper.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	Viper.AutomaticEnv()

	fs := ROOT_COMMAND.Flags()
	for _, f := range append(agentFlags, deprecatedFlags...) {
		f.register(fs)
	}

	fs.SetNormalizeFunc(wordSepNormalizeFunc)
	deprecateFlags()

	fs.VisitAll(func(flag *flag.Flag) {
		if err := Viper.BindPFlag(strings.ReplaceAll(flag.Name, "-", "_"), fs.Lookup(flag.Name)); err != nil {
			return
		}

		oldKey := strings.ToUpper(LegacyEnvPrefix + agent_config.KeyDelimiter + strings.ReplaceAll(flag.Name, "-", agent_config.KeyDelimiter))
		newKey := strings.ToUpper(EnvPrefix + agent_config.KeyDelimiter + strings.ReplaceAll(flag.Name, "-", agent_config.KeyDelimiter))

		if os.Getenv(oldKey) != "" && os.Getenv(newKey) == "" {
			if err := os.Setenv(newKey, os.Getenv(oldKey)); err != nil {
				log.Warnf("Failed to set environment variable %s: %v", newKey, err)
			}
			MigratedEnv = true
		}

		err := Viper.BindEnv(flag.Name)
		if err != nil {
			log.Warnf("Error occurred binding env %s: %v", flag.Name, err)
		}
	})
}

func RegisterConfigFile(dynamicConfFilePath string, confFileName string, confPaths ...string) (string, error) {
	cfg, err := SeekConfigFileInPaths(confFileName, confPaths...)
	if err != nil {
		return cfg, err
	}

	setDynamicConfigFileAbsPath(dynamicConfFilePath)
	if err := LoadPropertiesFromFile(cfg); err != nil {
		log.Fatalf("Unable to load properties from config files (%s, %s) - %v", cfg, dynamicConfFilePath, err)
	}

	return cfg, nil
}

func RegisterRunner(r func(cmd *cobra.Command, args []string)) {
	ROOT_COMMAND.Run = r
}

func GetConfig(clientId string) (*Config, error) {
	var extensions []string

	for _, extension := range Viper.GetStringSlice(agent_config.ExtensionsKey) {
		if agent_config.IsKnownExtension(extension) {
			extensions = append(extensions, extension)
		} else {
			log.Warnf("Ignoring unknown extension %s that was configured", extension)
		}
	}

	config := &Config{
		Version:               Viper.GetString(VersionKey),
		Path:                  Viper.GetString(ConfigPathKey),
		DynamicConfigPath:     Viper.GetString(DynamicConfigPathKey),
		ClientID:              clientId,
		CloudAccountID:        Viper.GetString(CloudAccountIdKey),
		Server:                getServer(),
		AgentAPI:              getAgentAPI(),
		ConfigDirs:            Viper.GetString(ConfigDirsKey),
		Log:                   getLog(),
		TLS:                   getTLS(),
		Nginx:                 getNginx(),
		Dataplane:             getDataplane(),
		AgentMetrics:          getMetrics(),
		Features:              Viper.GetStringSlice(agent_config.FeaturesKey),
		Extensions:            extensions,
		Tags:                  Viper.GetStringSlice(TagsKey),
		Updated:               filePathUTime(Viper.GetString(DynamicConfigPathKey)),
		AllowedDirectoriesMap: map[string]struct{}{},
		DisplayName:           Viper.GetString(DisplayNameKey),
		InstanceGroup:         Viper.GetString(InstanceGroupKey),
		IgnoreDirectives:      Viper.GetStringSlice(IgnoreDirectivesKey),
		QueueSize:             Viper.GetInt(QueueSizeKey),
	}

	for _, dir := range strings.Split(config.ConfigDirs, ":") {
		if dir != "" {
			config.AllowedDirectoriesMap[dir] = struct{}{}
		}
	}
	config.Server.Target = fmt.Sprintf("%s:%d", config.Server.Host, config.Server.GrpcPort)

	if err := validateTLSOptions(config); err != nil {
		return nil, err
	}

	log.Tracef("Agent config, %v", config)
	return config, nil
}

// UpdateAgentConfig updates the Agent config on disk with the tags and features that are
// passed into it. A bool is returned indicating if the Agent config was
// overwritten or not.
func UpdateAgentConfig(systemId string, updateTags []string, updateFeatures []string) (bool, error) {
	// Get current config on disk
	cfgMu.Lock()
	defer cfgMu.Unlock()
	config, err := GetConfig(systemId)
	if err != nil {
		log.Errorf("Failed to register config: %v", err)
		return false, err
	}

	// Update nil valued updateTags to empty slice for comparison
	if updateTags == nil {
		updateTags = []string{}
	}

	if updateFeatures == nil {
		updateFeatures = []string{}
	}

	// Sort tags and compare them
	sort.Strings(updateTags)
	sort.Strings(config.Tags)
	synchronizedTags := reflect.DeepEqual(updateTags, config.Tags)

	Viper.Set(TagsKey, updateTags)
	config.Tags = Viper.GetStringSlice(TagsKey)

	// Needed for legacy reasons.
	// Remove Features_ prefix from the feature strings.
	// This is needed for management servers that are sending features before sdk version v2.23.0
	for index, feature := range updateFeatures {
		updateFeatures[index] = strings.Replace(feature, "features_", "", 1)
	}
	sort.Strings(updateFeatures)
	sort.Strings(config.Features)
	synchronizedFeatures := reflect.DeepEqual(updateFeatures, config.Features)

	Viper.Set(agent_config.FeaturesKey, updateFeatures)
	config.Features = Viper.GetStringSlice(agent_config.FeaturesKey)

	// If the features are already synchronized there is no need to overwrite
	if synchronizedTags && synchronizedFeatures {
		log.Debug("Manager and Local tags and features are already synchronized")
		return false, nil
	}

	// Get the dynamic config path and use default dynamic config path if it's not
	// already set.
	dynamicCfgPath := Viper.GetString(DynamicConfigPathKey)
	if dynamicCfgPath == "" {
		dynamicCfgPath = getDefaultDynamicConfPath()
	}

	// Overwrite existing nginx-agent.conf with updated config
	updatedConfBytes, err := yaml.Marshal(config)
	if err != nil {
		return false, err
	}

	updatedConfBytes = append([]byte(dynamicConfigUsageComment), updatedConfBytes...)

	err = os.WriteFile(dynamicCfgPath, updatedConfBytes, 0)
	if err != nil {
		return false, err
	}

	config.Updated = filePathUTime(dynamicCfgPath)

	log.Infof("Successfully updated agent config (%s)", dynamicCfgPath)

	return true, nil
}

func getMetrics() AgentMetrics {
	return AgentMetrics{
		BulkSize:           Viper.GetInt(MetricsBulkSize),
		ReportInterval:     Viper.GetDuration(MetricsReportInterval),
		CollectionInterval: Viper.GetDuration(MetricsCollectionInterval),
		Mode:               Viper.GetString(MetricsMode),
		Backoff:            getMetricsBackOff(),
	}
}

func getLog() LogConfig {
	return LogConfig{
		Level: Viper.GetString(LogLevel),
		Path:  Viper.GetString(LogPath),
	}
}

func getDataplane() Dataplane {
	return Dataplane{
		Status: Status{
			PollInterval:   Viper.GetDuration(DataplaneStatusPoll),
			ReportInterval: Viper.GetDuration(DataplaneStatusReportInterval),
		},
	}
}

func getNginx() Nginx {
	return Nginx{
		ExcludeLogs:                  Viper.GetString(NginxExcludeLogs),
		Debug:                        Viper.GetBool(NginxDebug),
		NginxCountingSocket:          Viper.GetString(NginxCountingSocket),
		NginxClientVersion:           Viper.GetInt(NginxClientVersion),
		ConfigReloadMonitoringPeriod: Viper.GetDuration(NginxConfigReloadMonitoringPeriod),
		TreatWarningsAsErrors:        Viper.GetBool(NginxTreatWarningsAsErrors),
		API: &NginxAPI{
			URL: Viper.GetString(NginxApiURLKey),
			TLS: TLSConfig{
				Ca:               Viper.GetString(NginxApiTlsCa),
				MinVersion:       Viper.GetString(NginxApiTlsMinVersion),
				CurvePreferences: Viper.GetStringSlice(NginxApiTlsCurvePreferences),
			},
		},
	}
}

func getServer() Server {
	return Server{
		Host:     Viper.GetString(ServerHost),
		GrpcPort: Viper.GetInt(ServerGrpcPort),
		Token:    Viper.GetString(ServerToken),
		Metrics:  Viper.GetString(ServerMetrics),
		Command:  Viper.GetString(ServerCommand),
		Backoff:  getBackOff(),
	}
}

func getBackOff() Backoff {
	return Backoff{
		InitialInterval:     Viper.GetDuration(BackoffInitialInterval),
		RandomizationFactor: Viper.GetFloat64(BackoffRandomizationFactor),
		Multiplier:          Viper.GetFloat64(BackoffMultiplier),
		MaxInterval:         Viper.GetDuration(BackoffMaxInterval),
		MaxElapsedTime:      Viper.GetDuration(BackoffMaxElapsedTime),
	}
}

func getMetricsBackOff() Backoff {
	return Backoff{
		InitialInterval:     Viper.GetDuration(BackoffMetricsInitialInterval),
		RandomizationFactor: Viper.GetFloat64(BackoffMetricsRandomizationFactor),
		Multiplier:          Viper.GetFloat64(BackoffMetricsMultiplier),
		MaxInterval:         Viper.GetDuration(BackoffMetricsMaxInterval),
		MaxElapsedTime:      Viper.GetDuration(BackoffMetricsMaxElapsedTime),
	}
}

func getAgentAPI() AgentAPI {
	return AgentAPI{
		Host: Viper.GetString(AgentAPIHost),
		Port: Viper.GetInt(AgentAPIPort),
		Cert: Viper.GetString(AgentAPICert),
		Key:  Viper.GetString(AgentAPIKey),
	}
}

func getTLS() TLSConfig {
	return TLSConfig{
		Enable:           Viper.GetBool(TlsEnable),
		Cert:             Viper.GetString(TlsCert),
		Key:              Viper.GetString(TlsPrivateKey),
		Ca:               Viper.GetString(TlsCa),
		SkipVerify:       Viper.GetBool(TlsSkipVerify),
		MinVersion:       Viper.GetString(TlsMinVersion),
		CurvePreferences: Viper.GetStringSlice(TlsCurvePreferences),
	}
}

// TLSOptions parses MinVersion and CurvePreferences into tlsutil.Options.
func (t TLSConfig) TLSOptions() (tlsutil.Options, error) {
	return tlsutil.NewOptions(t.MinVersion, t.CurvePreferences)
}

func validateTLSOptions(config *Config) error {
	tlsOptions, err := config.TLS.TLSOptions()
	if err != nil {
		return fmt.Errorf("invalid %s settings: %w", TlsKey, err)
	}
	warnTLSOptions(TlsKey, tlsOptions)
	if !config.TLS.Enable && (tlsOptions.MinVersion == tls.VersionTLS13 || len(tlsOptions.CurvePreferences) > 0) {
		log.Warnf("%s or %s is set but %s is false; the settings have no effect", TlsMinVersion, TlsCurvePreferences, TlsEnable)
	}

	if config.Nginx.API != nil {
		apiTLSOptions, err := config.Nginx.API.TLS.TLSOptions()
		if err != nil {
			return fmt.Errorf("invalid nginx API TLS settings: %w", err)
		}
		warnTLSOptions("nginx API TLS", apiTLSOptions)
	}

	return nil
}

func warnTLSOptions(name string, tlsOptions tlsutil.Options) {
	if tlsOptions.IsPostQuantumOnly() && tlsOptions.MinVersion != tls.VersionTLS13 {
		log.Warnf("%s curve_preferences only allows post-quantum groups, which require TLS 1.3; "+
			"connections to TLS 1.2 servers will fail. Set min_version to \"1.3\" to make this explicit", name)
	}
}

func LoadPropertiesFromFile(cfg string) error {
	Viper.SetConfigFile(cfg)
	Viper.SetConfigType(ConfigFileType)
	err := Viper.MergeInConfig()
	if err != nil {
		return fmt.Errorf("error loading config file %s: %v", cfg, err)
	}

	// Get the dynamic config path and use default dynamic config path if it's not
	// already set.
	dynamicCfgPath := Viper.GetString(DynamicConfigPathKey)
	if dynamicCfgPath == "" {
		dynamicCfgPath = getDefaultDynamicConfPath()
	}

	dynamicCfgDir, dynamicCfgFile := filepath.Split(dynamicCfgPath)

	// Get dynamic file, if it doesn't exist create it.
	_, err = os.Stat(dynamicCfgPath)
	if err == nil {
		log.Debugf("Checking if features need to be purged from dynamic config: %s", dynamicCfgPath)

		dynCfg, err := os.Open(dynamicCfgPath)
		if err != nil {
			return fmt.Errorf("error attempting to open dynamic config (%s): %v", dynamicCfgPath, err)
		}
		defer dynCfg.Close()
		featuresAreSet, cleanDynCfgContent, err := removeFeatures(dynCfg)
		if err != nil {
			return fmt.Errorf("error updating dynamic config with features removed (%s): %v", dynamicCfgPath, err)
		}

		if featuresAreSet {
			err = os.WriteFile(dynamicCfgPath, cleanDynCfgContent, 0o640)
			if err != nil {
				return fmt.Errorf("error attempting to update dynamic config (%s): %v", dynamicCfgPath, err)
			}

			log.Info("Dynamic config purged successfully. Previously enabled features have been removed")
		}
	} else if errors.Is(err, fs.ErrNotExist) {
		log.Infof("Writing the following file to disk: %s", dynamicCfgPath)
		err = os.MkdirAll(dynamicCfgDir, 0o750)
		if err != nil {
			return fmt.Errorf("error attempting to create directory for dynamic config (%s): %v", dynamicCfgDir, err)
		}

		err = os.WriteFile(dynamicCfgPath, []byte(dynamicConfigUsageComment), 0o640)
		if err != nil {
			return fmt.Errorf("error attempting to create dynamic config (%s): %v", dynamicCfgPath, err)
		}
	} else if err != nil {
		log.Warnf("Unable to read dynamic config (%s): %v", dynamicCfgPath, err)
	}

	// Load properties from existing file
	log.Debugf("Loading dynamic properties from file: %s", dynamicCfgPath)
	Viper.AddConfigPath(dynamicCfgDir)
	Viper.SetConfigName(dynamicCfgFile)
	err = Viper.MergeInConfig()
	if err != nil {
		return fmt.Errorf("error loading file %s: %v", dynamicCfgPath, err)
	}

	return nil
}

// removeFeatures removes enabled features from dynamic config content
func removeFeatures(readFile io.Reader) (bool, []byte, error) {
	fileScanner := bufio.NewScanner(readFile)

	fileScanner.Split(bufio.ScanLines)

	var bs []byte
	buf := bytes.NewBuffer(bs)

	var featuresSet bool

	for fileScanner.Scan() {
		if strings.HasPrefix(fileScanner.Text(), "features") {
			featuresSet = true
			for fileScanner.Scan() {
				if !strings.HasPrefix(strings.TrimSpace(fileScanner.Text()), "-") {
					_, err := buf.Write(fileScanner.Bytes())
					if err != nil {
						return featuresSet, nil, err
					}
					break
				}
			}
		} else {
			_, err := buf.Write(fileScanner.Bytes())
			if err != nil {
				return featuresSet, nil, err
			}
		}

		_, err := buf.WriteString("\n")
		if err != nil {
			return featuresSet, nil, err
		}
	}

	return featuresSet, buf.Bytes(), nil
}

func setDynamicConfigFileAbsPath(dynamicCfgPath string) {
	Viper.Set(DynamicConfigPathKey, dynamicCfgPath)
	log.Debugf("Set dynamic agent config file: %s", dynamicCfgPath)
}

func wordSepNormalizeFunc(f *flag.FlagSet, name string) flag.NormalizedName {
	from := []string{"_", "."}
	to := "-"
	for _, sep := range from {
		name = strings.ReplaceAll(name, sep, to)
	}
	return flag.NormalizedName(name)
}

func SeekConfigFileInPaths(configName string, searchPaths ...string) (string, error) {
	for _, p := range searchPaths {
		f := filepath.Join(p, configName)
		if _, err := os.Stat(f); err == nil {
			return f, nil
		}
	}
	return "", fmt.Errorf("a valid configuration has not been found in any of the search paths")
}

func filePathUTime(path string) time.Time {
	s, err := os.Stat(path)
	if err != nil {
		log.Warnf("Unable to determine the modified time of %s: %s. Defaulting the value to Now", path, err)
		return time.Now()
	}
	return s.ModTime()
}

func CheckAndSetDefault(attribute interface{}, defaultValue interface{}) {
	if value, ok := attribute.(*string); ok {
		if *value == "" {
			*value = defaultValue.(string)
		}
	} else if value, ok := attribute.(*time.Duration); ok {
		if *value == 0*time.Second {
			*value = defaultValue.(time.Duration)
		}
	} else if value, ok := attribute.(*int); ok {
		if *value == int(0) {
			*value = defaultValue.(int)
		}
	}
}
