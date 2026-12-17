package convert

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

// TestSemanticPluginsHaveEmbeddingsAndVectorDB converts every golden input and
// checks the output. ai-proxy-advanced requires config.embeddings and
// config.vectordb for the semantic algorithm. AIGW 2.4 rejects a plugin that
// lacks either in its schema, and the data plane then refuses the whole config
// for every route. A code path that builds a plugin without them, such as a
// generated lifecycle route, must fail here and not on a data plane. It
// converts the inputs and does not read expected.yaml, so it still fails when a
// golden is regenerated with the bug.
func TestSemanticPluginsHaveEmbeddingsAndVectorDB(t *testing.T) {
	dirs, err := filepath.Glob("testdata/*")
	require.NoError(t, err)

	semantic := 0
	for _, dir := range dirs {
		info, err := os.Stat(dir)
		if err != nil || !info.IsDir() {
			continue
		}
		in, err := os.ReadFile(filepath.Join(dir, "input.yaml"))
		require.NoError(t, err, "read input")
		opts := loadOptions(t, dir)
		encode := encodeYAML
		if opts.OutputMode == "db-less" {
			encode = encodeDBLessYAML
		}
		got, _, err := encode(in, opts.Options)
		require.NoError(t, err, "convert %s", dir)

		var doc map[string]any
		require.NoError(t, yaml.Unmarshal(got, &doc), "parse the output of %s", dir)
		plugins, _ := doc["plugins"].([]any)
		for _, p := range plugins {
			plugin, _ := p.(map[string]any)
			if plugin["name"] != "ai-proxy-advanced" {
				continue
			}
			config, _ := plugin["config"].(map[string]any)
			balancer, _ := config["balancer"].(map[string]any)
			if balancer["algorithm"] != "semantic" {
				continue
			}
			semantic++
			require.Contains(t, config, "embeddings",
				"%s: semantic plugin on route %v has no embeddings", dir, plugin["route"])
			require.Contains(t, config, "vectordb",
				"%s: semantic plugin on route %v has no vectordb", dir, plugin["route"])
		}
	}
	require.Positive(t, semantic, "no fixture has a semantic plugin, so the check would pass for nothing")
}
