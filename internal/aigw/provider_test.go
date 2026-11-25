package aigw

import (
	"reflect"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

func TestProviderAuthWithOneFieldIsKept(t *testing.T) {
	values := map[string]string{
		"headers":                      "[{name: x-key, value: x}]",
		"params":                       "[{name: key, value: x, location: query}]",
		"use_managed_identity":         "true",
		"use_gcp_service_account":      "true",
		"workload_identity_federation": "{source: aws-iam}",
	}
	authType := reflect.TypeFor[ProviderAuth]()
	for i := range authType.NumField() {
		field := strings.Split(authType.Field(i).Tag.Get("yaml"), ",")[0]
		value, ok := values[field]
		if !ok {
			value = "x"
		}
		t.Run(field, func(t *testing.T) {
			var p Provider
			in := "{name: p, type: openai, config: {auth: {" + field + ": " + value + "}}}"
			require.NoError(t, yaml.Unmarshal([]byte(in), &p))
			require.True(t, p.Config.HasAuth())
			require.False(t, reflect.ValueOf(p.Config.Auth).Field(i).IsZero())
		})
	}
}
