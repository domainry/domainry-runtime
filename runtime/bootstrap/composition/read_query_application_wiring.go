package composition

import (
	"fmt"

	"github.com/domainry/domainry-runtime/pkg/runtimeext"
	readqueryapplication "github.com/domainry/domainry-runtime/runtime/application/readquery"
	readquerymodel "github.com/domainry/domainry-runtime/runtime/domain/readquery/model"
	readqueryservice "github.com/domainry/domainry-runtime/runtime/domain/readquery/service"
)

func initializeReadQueries(services *runtimeAssembly, definitions []runtimeext.ReadQueryDefinition) {
	if services == nil {
		return
	}
	sources := make([]readquerymodel.SourceDefinition, len(definitions))
	for index, definition := range definitions {
		sources[index] = readquerymodel.SourceDefinition{Key: definition.Key, Query: definition.Query}
	}
	catalog, err := readqueryservice.CompileCatalog(sources, services.Schema().Objects)
	if err != nil {
		panic(fmt.Sprintf("compile project ReadQueries: %v", err))
	}
	if len(definitions) > 0 && services.objectQueries == nil {
		panic("compile project ReadQueries: ObjectQuery executor is unavailable")
	}
	services.readQueryApplicationService = readqueryapplication.NewApplicationService(catalog, services.objectQueries, services.recordApplicationService)
}
