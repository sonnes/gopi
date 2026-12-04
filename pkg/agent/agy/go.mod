module github.com/sonnes/gopi/pkg/agent/agy

go 1.27

require (
	github.com/sonnes/gopi v0.0.4
	github.com/sonnes/gopi/pkg/agent/acp v0.0.0-00010101000000-000000000000
	github.com/stretchr/testify v1.11.1
)

require (
	github.com/bmatcuk/doublestar/v4 v4.10.2 // indirect
	github.com/davecgh/go-spew v1.1.1 // indirect
	github.com/google/jsonschema-go v0.4.3 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/pmezard/go-difflib v1.0.0 // indirect
	go.yaml.in/yaml/v4 v4.0.0-rc.6 // indirect
	gopkg.in/yaml.v3 v3.0.1 // indirect
)

// The replaces build this module against the code in this repository.
// A program that requires this module ignores them.
replace (
	github.com/sonnes/gopi => ../../..
	github.com/sonnes/gopi/pkg/agent/acp => ../acp
)
