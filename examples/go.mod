module github.com/alexedtionweb/niro-stream/examples

go 1.26.10

require (
	github.com/alexedtionweb/niro-stream v0.0.0
	github.com/alexedtionweb/niro-stream/plugin/adsl v0.0.0
	github.com/alexedtionweb/niro-stream/plugin/dsl v0.0.0
	github.com/alexedtionweb/niro-stream/plugin/flowjudge v0.0.0
	github.com/alexedtionweb/niro-stream/provider/anthropic v0.0.0
	github.com/alexedtionweb/niro-stream/provider/bedrock v0.0.0-00010101000000-000000000000
	github.com/alexedtionweb/niro-stream/provider/elevenlabs v0.0.0
	github.com/alexedtionweb/niro-stream/provider/google v0.0.0-00010101000000-000000000000
	github.com/alexedtionweb/niro-stream/provider/openai v0.0.0
	github.com/alexedtionweb/niro-stream/provider/openrouter v0.0.0
	github.com/alexedtionweb/niro-stream/provider/realtime v0.0.0-00010101000000-000000000000
	github.com/aws/aws-sdk-go-v2/config v1.27.27
	github.com/spf13/cobra v1.10.2
	github.com/spf13/viper v1.21.0
)

require (
	cloud.google.com/go v0.116.0 // indirect
	cloud.google.com/go/auth v0.20.0 // indirect
	cloud.google.com/go/compute/metadata v0.9.0 // indirect
	github.com/OpenRouterTeam/go-sdk v0.9.116 // indirect
	github.com/anthropics/anthropic-sdk-go v1.26.0 // indirect
	github.com/aws/aws-sdk-go-v2 v1.47.3 // indirect
	github.com/aws/aws-sdk-go-v2/aws/protocol/eventstream v1.7.22 // indirect
	github.com/aws/aws-sdk-go-v2/credentials v1.17.27 // indirect
	github.com/aws/aws-sdk-go-v2/feature/ec2/imds v1.16.11 // indirect
	github.com/aws/aws-sdk-go-v2/internal/configsources v1.5.6 // indirect
	github.com/aws/aws-sdk-go-v2/internal/endpoints/v2 v2.8.6 // indirect
	github.com/aws/aws-sdk-go-v2/internal/ini v1.8.0 // indirect
	github.com/aws/aws-sdk-go-v2/service/bedrockruntime v1.63.4 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/accept-encoding v1.11.3 // indirect
	github.com/aws/aws-sdk-go-v2/service/internal/presigned-url v1.11.17 // indirect
	github.com/aws/aws-sdk-go-v2/service/sso v1.22.4 // indirect
	github.com/aws/aws-sdk-go-v2/service/ssooidc v1.26.4 // indirect
	github.com/aws/aws-sdk-go-v2/service/sts v1.30.3 // indirect
	github.com/aws/smithy-go v1.28.5 // indirect
	github.com/cespare/xxhash/v2 v2.3.0 // indirect
	github.com/expr-lang/expr v1.18.1 // indirect
	github.com/felixge/httpsnoop v1.1.0 // indirect
	github.com/fsnotify/fsnotify v1.9.0 // indirect
	github.com/go-logr/logr v1.4.4 // indirect
	github.com/go-logr/stdr v1.2.2 // indirect
	github.com/go-viper/mapstructure/v2 v2.4.0 // indirect
	github.com/google/go-cmp v0.7.0 // indirect
	github.com/google/s2a-go v0.1.9 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/googleapis/enterprise-certificate-proxy v0.3.15 // indirect
	github.com/googleapis/gax-go/v2 v2.22.0 // indirect
	github.com/gorilla/websocket v1.5.3 // indirect
	github.com/inconshreveable/mousetrap v1.1.0 // indirect
	github.com/openai/openai-go v0.1.0-beta.10 // indirect
	github.com/pelletier/go-toml/v2 v2.2.4 // indirect
	github.com/sagikazarmark/locafero v0.11.0 // indirect
	github.com/sourcegraph/conc v0.3.1-0.20240121214520-5f936abd7ae8 // indirect
	github.com/spf13/afero v1.15.0 // indirect
	github.com/spf13/cast v1.10.0 // indirect
	github.com/spf13/pflag v1.0.10 // indirect
	github.com/spyzhov/ajson v0.9.6 // indirect
	github.com/subosito/gotenv v1.6.0 // indirect
	github.com/theory/jsonpath v0.11.0 // indirect
	github.com/tidwall/gjson v1.18.0 // indirect
	github.com/tidwall/match v1.1.1 // indirect
	github.com/tidwall/pretty v1.2.1 // indirect
	github.com/tidwall/sjson v1.2.5 // indirect
	go.opentelemetry.io/auto/sdk v1.2.1 // indirect
	go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp v0.69.0 // indirect
	go.opentelemetry.io/otel v1.47.0 // indirect
	go.opentelemetry.io/otel/log v1.47.0 // indirect
	go.opentelemetry.io/otel/metric v1.47.0 // indirect
	go.opentelemetry.io/otel/trace v1.47.0 // indirect
	go.yaml.in/yaml/v3 v3.0.5 // indirect
	golang.org/x/crypto v0.55.0 // indirect
	golang.org/x/net v0.58.0 // indirect
	golang.org/x/sync v0.25.0 // indirect
	golang.org/x/sys v0.47.0 // indirect
	golang.org/x/text v0.41.0 // indirect
	google.golang.org/api v0.278.0 // indirect
	google.golang.org/genai v1.48.0 // indirect
	google.golang.org/genproto/googleapis/rpc v0.0.0-20260706201446-f0a921348800 // indirect
	google.golang.org/grpc v1.84.0 // indirect
	google.golang.org/protobuf v1.36.11 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

replace (
	github.com/alexedtionweb/niro-stream => ..
	github.com/alexedtionweb/niro-stream/plugin/adsl => ../plugin/adsl
	github.com/alexedtionweb/niro-stream/plugin/dsl => ../plugin/dsl
	github.com/alexedtionweb/niro-stream/plugin/flowjudge => ../plugin/flowjudge
	github.com/alexedtionweb/niro-stream/provider/anthropic => ../provider/anthropic
	github.com/alexedtionweb/niro-stream/provider/bedrock => ../provider/bedrock
	github.com/alexedtionweb/niro-stream/provider/elevenlabs => ../provider/elevenlabs
	github.com/alexedtionweb/niro-stream/provider/google => ../provider/google
	github.com/alexedtionweb/niro-stream/provider/openai => ../provider/openai
	github.com/alexedtionweb/niro-stream/provider/openrouter => ../provider/openrouter
	github.com/alexedtionweb/niro-stream/provider/realtime => ../provider/realtime
)
