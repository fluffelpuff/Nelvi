//go:build !nelvi_dev

package observability

type developerLogState struct{}

func (*developerLogState) publishDeveloperLog(string, string, map[string]any) {}
