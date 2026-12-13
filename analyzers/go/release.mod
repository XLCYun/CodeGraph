module github.com/XLCYun/CodeGraph/analyzers/go

go 1.26.0

require (
	github.com/XLCYun/CodeGraph v0.0.0
	github.com/santhosh-tekuri/jsonschema/v6 v6.0.2
	golang.org/x/mod v0.44.0
	golang.org/x/text v0.14.0
	golang.org/x/tools v0.54.0
)

require golang.org/x/sync v0.25.0 // indirect

replace github.com/XLCYun/CodeGraph => ../..
