package publicationmodel

import "github.com/domainry/domainry-foundation/entityid"

// NotificationMessageID identifies one durable publication in the producer's
// application. It is available before commit, independently of the remote event.
func NotificationMessageID(tenantID, applicationKey, sourceEventID string) (string, error) {
	return entityid.Derive("pubmsg", "runtime.notification.saas", tenantID, applicationKey, sourceEventID)
}
