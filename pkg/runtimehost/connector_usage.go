package runtimehost

import (
	"encoding/json"
	"fmt"
	"io"
	"os"

	bootstrap "github.com/domainry/domainry-runtime/runtime/bootstrap/runtime"
)

func writeConnectorUsage(options Options, stdout, stderr io.Writer) int {
	checked, err := prepareCheckedProject(options, os.ReadFile)
	if err != nil {
		_ = json.NewEncoder(stderr).Encode(projectCheckResult(checked, err))
		return 1
	}
	usage, err := bootstrap.ProjectConnectorUsage(checked.extensions)
	if err == nil {
		err = json.NewEncoder(stdout).Encode(usage)
	}
	if err != nil {
		fmt.Fprintln(stderr, "cannot export project connector usage:", err)
		return 1
	}
	return 0
}
