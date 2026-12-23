package deployment

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type fakeRunner struct {
	result string
	err    error
	args   []string
	calls  int
}

func (r *fakeRunner) Run(_ context.Context, a ...string) (string, error) {
	r.calls++
	r.args = a
	return r.result, r.err
}

const id = "1234567890abcdef1234567890abcdef1234567890abcdef1234567890abcdef"
const version = "26.11.0.26112021"

func envelope(body string) string {
	return `{"coreVersion":"` + version + `","response":{"protocol":"nelvi/1","type":"response","id":"host-maintenance","ok":true,"result":` + body + `}}`
}
func TestReadOnlyHostRPCSuccessAndArgv(t *testing.T) {
	r := &fakeRunner{result: envelope(`{"operationId":"12345678-1234-4234-8234-123456789abc","phase":"pending","targetRelease":"26.11.0.26112021"}`)}
	status, err := rpcReadStatus(context.Background(), r, id, version)
	if err != nil {
		t.Fatal(err)
	}
	if status.OperationID != "12345678-1234-4234-8234-123456789abc" || status.Phase != "pending" || status.TargetRelease != version {
		t.Fatal("incorrect update status", status)
	}
	if strings.Join(r.args, " ") != "exec --user 0 "+id+" /nelvi/releases/"+version+"/bin/nelvi-core host-maintenance rpc system.deployment.status {}" {
		t.Fatal(r.args)
	}
}
func TestHostRPCRejectsForgeryAndMalformedReplies(t *testing.T) {
	cases := []string{
		envelope(`{"phase":"normal","active":false,"id":"bad"}`),
		envelope(`{"phase":"updating","active":false,"id":"maintenance-123"}`),
		envelope(`{"phase":"unknown","active":true,"id":"maintenance-123"}`),
		strings.Replace(envelope(`{"phase":"idle"}`), `"ok":true`, `"ok":false`, 1),
		strings.Replace(envelope(`{"phase":"idle"}`), version, "26.11.0.0000000", 1),
		strings.Replace(envelope(`{"phase":"idle"}`), `"host-maintenance"`, `"wrong-id"`, 1),
		`not JSON`,
		strings.Repeat("x", 16<<10+1),
	}
	for _, input := range cases {
		r := &fakeRunner{result: input}
		if _, err := rpcReadStatus(context.Background(), r, id, version); err == nil {
			t.Fatalf("accepted invalid response %.120q", input)
		}
	}
}
func TestHostRPCRejectsInvalidIdentityWithoutCallingDocker(t *testing.T) {
	r := &fakeRunner{err: errors.New("unavailable")}
	for _, v := range []string{"bad", "../../bad", version + ";evil"} {
		if _, err := rpcReadStatus(context.Background(), r, id, v); err == nil {
			t.Fatal("accepted", v)
		}
	}
	if r.calls != 0 {
		t.Fatal("executed untrusted input")
	}
	if _, err := rpcReadStatus(context.Background(), r, id, version); err == nil {
		t.Fatal("missing Docker error")
	}
}
