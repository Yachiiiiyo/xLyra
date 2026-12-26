package agentctl

import (
	"net/http"

	"xlyra/server/internal/config"
	routeengine "xlyra/server/internal/router"
)

func routeRuleFeatures(params map[string]any) (func() routeengine.RuleFeatures, *callError) {
	sample := routeengine.RuleSample{
		Protocol:        stringParam(params, "protocol"),
		HasImage:        boolParam(params, "has_image", false),
		ReasoningEffort: stringParam(params, "reasoning_effort"),
		Time:            stringParam(params, "time"),
	}
	if tokens, ok := toInt(params["input_tokens"]); ok {
		sample.InputTokens = &tokens
	}
	features, err := routeengine.SampleRuleFeatures(sample, config.ResolveTimeZone().Location)
	if err != nil {
		return nil, newCallError(http.StatusBadRequest, ErrCodeInvalidArgument, err.Error())
	}
	return func() routeengine.RuleFeatures { return features }, nil
}
