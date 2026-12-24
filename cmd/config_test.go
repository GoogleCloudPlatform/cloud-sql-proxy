// Copyright 2024 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     https://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func assert[T comparable](t *testing.T, want, got T) {
	t.Helper()
	if got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestNewCommandWithConfigFile(t *testing.T) {
	tcs := []struct {
		desc   string
		args   []string
		setup  func()
		assert func(t *testing.T, c *Command)
	}{
		{
			desc:  "toml config file",
			args:  []string{"--config-file", "testdata/config-toml.toml"},
			setup: func() {},
			assert: func(t *testing.T, c *Command) {
				assert(t, 1, len(c.conf.Instances))
				assert(t, true, c.conf.Debug)
				assert(t, 5555, c.conf.Port)
				assert(t, true, c.conf.DebugLogs)
				assert(t, true, c.conf.IAMAuthN)
			},
		},
		{
			desc:  "yaml config file",
			args:  []string{"--config-file", "testdata/config-yaml.yaml"},
			setup: func() {},
			assert: func(t *testing.T, c *Command) {
				assert(t, 1, len(c.conf.Instances))
				assert(t, true, c.conf.Debug)
			},
		},
		{
			desc:  "json config file",
			args:  []string{"--config-file", "testdata/config-json.json"},
			setup: func() {},
			assert: func(t *testing.T, c *Command) {
				assert(t, 1, len(c.conf.Instances))
				assert(t, true, c.conf.Debug)
			},
		},
		{
			desc:  "config file with two instances",
			args:  []string{"--config-file", "testdata/two-instances.toml"},
			setup: func() {},
			assert: func(t *testing.T, c *Command) {
				assert(t, 2, len(c.conf.Instances))
			},
		},
		{
			desc: "instance argument overrides env config precedence",
			args: []string{"proj:region:inst"},
			setup: func() {
				t.Setenv("CSQL_PROXY_INSTANCE_CONNECTION_NAME", "p:r:i")
			},
			assert: func(t *testing.T, c *Command) {
				assert(t, "proj:region:inst", c.conf.Instances[0].Name)
			},
		},
		{
			desc: "instance env overrides config file precedence",
			args: []string{"--config-file", "testdata/config-json.json"},
			setup: func() {
				t.Setenv("CSQL_PROXY_INSTANCE_CONNECTION_NAME", "p:r:i")
			},
			assert: func(t *testing.T, c *Command) {
				assert(t, "p:r:i", c.conf.Instances[0].Name)
			},
		},
		{
			desc: "flag overrides env config precedence",
			args: []string{"proj:region:inst", "--debug"},
			setup: func() {
				t.Setenv("CSQL_PROXY_DEBUG", "false")
			},
			assert: func(t *testing.T, c *Command) {
				assert(t, true, c.conf.Debug)
			},
		},
		{
			desc: "flag overrides config file precedence",
			args: []string{
				"proj:region:inst",
				"--config-file", "testdata/config-toml.toml",
				"--debug",
			},
			setup: func() {},
			assert: func(t *testing.T, c *Command) {
				assert(t, true, c.conf.Debug)
			},
		},
		{
			desc: "env overrides config file precedence",
			args: []string{
				"proj:region:inst",
				"--config-file", "testdata/config-toml.toml",
			},
			setup: func() {
				t.Setenv("CSQL_PROXY_DEBUG", "false")
			},
			assert: func(t *testing.T, c *Command) {
				assert(t, false, c.conf.Debug)
			},
		},
		{
			desc: "specific config file extension prioritization",
			args: []string{
				"proj:region:inst",
				"--config-file", "testdata/priority.toml",
			},
			setup: func() {},
			assert: func(t *testing.T, c *Command) {
				// priority.toml has max-connections = 5555 and port = 5555
				// priority.json has max-connections = 6666 and port = 6666
				assert(t, uint64(5555), c.conf.MaxConnections)
				assert(t, 5555, c.conf.Port)
			},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			tc.setup()

			cmd, err := invokeProxyCommand(tc.args)
			if err != nil {
				t.Fatalf("want error = nil, got = %v", err)
			}

			tc.assert(t, cmd)
		})
	}
}

func TestNewCommandWithInvalidConfigValues(t *testing.T) {
	tcs := []struct {
		desc     string
		config   string
		envName  string
		envValue string
		want     []string
	}{
		{
			desc:     "env duration without a unit",
			envName:  "CSQL_PROXY_MAX_SIGTERM_DELAY",
			envValue: "30",
			want:     []string{"CSQL_PROXY_MAX_SIGTERM_DELAY", "--max-sigterm-delay"},
		},
		{
			desc:     "env boolean that is not true or false",
			envName:  "CSQL_PROXY_PRIVATE_IP",
			envValue: "yes",
			want:     []string{"CSQL_PROXY_PRIVATE_IP", "--private-ip"},
		},
		{
			desc:     "env port that is a URL without a port",
			envName:  "CSQL_PROXY_PORT",
			envValue: "tcp://oops",
			want:     []string{"CSQL_PROXY_PORT", "--port"},
		},
		{
			desc:    "config file duration without a unit",
			config:  `{"max-sigterm-delay": 30}`,
			envName: "CSQL_PROXY_MAX_SIGTERM_DELAY",
			want:    []string{"config.json", "--max-sigterm-delay"},
		},
		{
			desc:    "config file number that a float64 cannot hold",
			config:  `{"max-connections": 9007199254740993}`,
			envName: "CSQL_PROXY_MAX_CONNECTIONS",
			want:    []string{"config.json", "--max-connections"},
		},
	}

	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			args := []string{"proj:region:inst"}
			// An empty variable counts as not set.
			t.Setenv(tc.envName, tc.envValue)
			if tc.config != "" {
				args = append(args, "--config-file", writeConfigFile(t, tc.config))
			}

			_, err := invokeProxyCommand(args)
			if err == nil {
				t.Fatal("want error != nil, got = nil")
			}
			for _, want := range tc.want {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("want error to name %v, got = %v", want, err)
				}
			}
		})
	}
}

func TestNewCommandWithLargeNumberInJSONConfigFile(t *testing.T) {
	t.Setenv("CSQL_PROXY_MAX_CONNECTIONS", "")
	t.Setenv("CSQL_PROXY_UNIX_SOCKET", "")
	f := writeConfigFile(t, `{"max-connections": 1000000, "unix-socket": 1e+06}`)

	c, err := invokeProxyCommand([]string{"proj:region:inst", "--config-file", f})
	if err != nil {
		t.Fatalf("want error = nil, got = %v", err)
	}
	assert(t, uint64(1_000_000), c.conf.MaxConnections)
	// The text for a string flag does not change.
	assert(t, "1e+06", c.conf.UnixSocket)
}

func TestNewCommandIgnoresUnrelatedEnvVars(t *testing.T) {
	tcs := []struct {
		desc     string
		envName  string
		envValue string
	}{
		{
			desc:     "version is not configuration",
			envName:  "CSQL_PROXY_VERSION",
			envValue: "2.28.4",
		},
		{
			desc:     "Kubernetes variable for a Service named csql-proxy",
			envName:  "CSQL_PROXY_PORT",
			envValue: "tcp://10.0.0.1:5432",
		},
	}

	for _, tc := range tcs {
		t.Run(tc.desc, func(t *testing.T) {
			t.Setenv(tc.envName, tc.envValue)

			c, err := invokeProxyCommand([]string{"proj:region:inst"})
			if err != nil {
				t.Fatalf("want error = nil, got = %v", err)
			}
			assert(t, 0, c.conf.Port)
		})
	}
}

func writeConfigFile(t *testing.T, content string) string {
	t.Helper()
	f := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(f, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}
