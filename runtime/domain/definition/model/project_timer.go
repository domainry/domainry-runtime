package definitionmodel

// RecordTimerCapability binds one record Action to one named purpose.
// The worker operation must be an internal, replay-safe record Action.
type RecordTimerCapability struct {
	Purpose      string
	Operation    string
	TargetAction string
}

const (
	RecordTimerSchedule = "schedule"
	RecordTimerCancel   = "cancel"
	RecordTimerFire     = "fire"
)
