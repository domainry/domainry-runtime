package runtime

import (
	identitysdk "github.com/domainry/domainry-identity-sdk"
	integrationsdk "github.com/domainry/domainry-integration-sdk"
	"github.com/domainry/domainry-runtime/runtime/bootstrap/composition"
)

// The project imports runtimehost, which itself imports this package. Expose
// the production sink only to the external project integration tests.
func IntegrationTriggerForTest(services *composition.RuntimeServices, resolver identitysdk.PrincipalResolver) integrationsdk.TriggerSink {
	return newRuntimeIntegrationTriggerSink(services, resolver)
}

func CallbackPrincipalsForTest() identitysdk.PrincipalResolver {
	return runtimeIdentityPrincipalResolverStub{}
}
