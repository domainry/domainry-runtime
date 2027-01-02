package contract

const (
	IdentityUserObjectKey             = "identity_user"
	IdentityOrganizationUnitObjectKey = "identity_organization_unit"
)

// IdentityUserReferenceField describes the label projection shared by
// project authoring and reference inputs. It is not the full User schema.
func IdentityUserReferenceField(key string) bool {
	return key == "id" || key == "name"
}

// IsFoundationObjectKey reports whether objectKey is owned by Foundation or
// Identity and can therefore be referenced without being declared as a
// Runtime business metadata object.
func IsFoundationObjectKey(objectKey string) bool {
	switch objectKey {
	case IdentityUserObjectKey, IdentityOrganizationUnitObjectKey:
		return true
	default:
		return false
	}
}
