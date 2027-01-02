package transport

import (
	"bytes"
	"encoding/json"
	"testing"

	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
)

func TestProjectEngineRecordPreservesReadOnlyOwnerDisplay(t *testing.T) {
	record := recordmodel.Record{
		RecordID: "task-1", Data: map[string]any{"owner": "user-1"},
		OwnerUserID: "user-1", OwnerUserName: "销售甲",
		CreateBy: "user-2", CreateByName: "采购乙",
	}
	projected := projectEngineRecord("crm_task", record)
	if projected.OwnerUserID != "user-1" || projected.OwnerUserName != "销售甲" {
		t.Fatalf("owner display projection = %+v", projected)
	}
	if _, present := projected.Fields["owner_user_name"]; present {
		t.Fatal("display name must not become a mutable business field")
	}
	if projected.CreatedByID != record.CreateBy || projected.CreatedByName != record.CreateByName {
		t.Fatalf("creator display projection = %+v", projected)
	}
	raw, err := json.Marshal(projected)
	if err != nil || bytes.Contains(raw, []byte(record.CreateBy)) || bytes.Contains(raw, []byte(record.CreateByName)) {
		t.Fatal("creator requires an explicit project projection")
	}
}
