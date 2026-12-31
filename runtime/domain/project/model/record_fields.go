package projectmodel

// Project policies may reference only business data. Runtime owns the
// identity, tenancy, timestamps, lifecycle markers and actor coordinates.
func (o Object) runtimeOwnsField(key string) bool {
	switch key {
	case "id", "record_id", o.Key + "_id", "tenant_id", "created_at", "updated_at", "deleted", "ext_info", "create_by", "update_by", "owner_user_id", "owner_org_id":
		return true
	}
	return false
}
