package update

// Phase records the verified host update progress.
type Phase string

const (
	Planned             Phase = "planned"
	BuiltVerified       Phase = "built-and-verified"
	AppStopped          Phase = "app-services-stopped"
	DinDOuterActivated  Phase = "dind-outer-activated"
	FilesActivated      Phase = "files-activated"
	ControllerActivated Phase = "controller-activated"
	CoreStarting        Phase = "core-starting"
	FrontendStarting    Phase = "frontend-starting"
	HandoverReady       Phase = "handover-ready"
	CoreCompleted       Phase = "core-completed"
	Committed           Phase = "committed"
)

var succession = map[Phase]Phase{
	Planned: BuiltVerified, BuiltVerified: AppStopped, AppStopped: DinDOuterActivated, DinDOuterActivated: FilesActivated,
	FilesActivated: ControllerActivated, ControllerActivated: CoreStarting, CoreStarting: FrontendStarting, FrontendStarting: HandoverReady, HandoverReady: CoreCompleted,
	CoreCompleted: Committed,
}

// A healthy DinD carrier needs no replacement. Controller activation is
// required even when its existing container is reused.
func nextJournalPhase(j DurableJournal) (Phase, bool) {
	if j.Phase == AppStopped && j.DinDImageID == "" {
		return FilesActivated, true
	}
	v, ok := succession[j.Phase]
	return v, ok
}
