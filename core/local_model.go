package core

import (
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"jig/modeladapter"
	"jig/workflow"
)

var credentialName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

func ValidModelEndpoint(raw string) bool { return modeladapter.ValidEndpoint(strings.TrimSpace(raw)) }

// ParseLocalModel checks the form without requiring the process to already
// have the environment variable. Applying a selection resolves it separately.
func ParseLocalModel(fields map[string]string) (*workflow.ModelConfig, error) {
	model := &workflow.ModelConfig{Model: strings.TrimSpace(fields["model"]), BaseURL: strings.TrimSpace(fields["model-base-url"]), APIKeyEnv: strings.TrimSpace(fields["api-key-env"]), TimeoutMS: workflow.DefaultTimeoutMS}
	if model.Model == "" || strings.ContainsRune(model.Model, 0) {
		return nil, errors.New("model 必须为非空模型名")
	}
	if !ValidModelEndpoint(model.BaseURL) {
		return nil, errors.New("model-base-url 必须是无凭据、查询参数或片段的 HTTP(S) 地址")
	}
	if raw := strings.TrimSpace(fields["model-timeout-ms"]); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > workflow.MaximumTimeoutMS {
			return nil, errors.New("model-timeout-ms 必须是 1 至 600000 的整数")
		}
		model.TimeoutMS = n
	}
	if model.APIKeyEnv != "" && !credentialName.MatchString(model.APIKeyEnv) {
		return nil, errors.New("api-key-env: must name an environment variable")
	}
	return model, nil
}

func ValidateLocalModel(fields map[string]string) (*workflow.ModelConfig, error) {
	model, err := ParseLocalModel(fields)
	if err != nil {
		return nil, err
	}
	if ref := model.APIKeyEnv; ref != "" {
		if key, ok := LookupCredential(model.BaseURL, ref); !ok || key == "" {
			if strings.HasPrefix(ref, "JIG_LOCAL_KEY_") {
				return nil, errors.New("本地凭据不可用，请重新输入或检查系统凭据库")
			}
			return nil, fmt.Errorf("credential environment variable %s is missing or empty", ref)
		}
	}
	return model, nil
}
