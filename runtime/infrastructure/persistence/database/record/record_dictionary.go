package record

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/domainry/domainry-foundation/apperror"
	shareddefinition "github.com/domainry/domainry-foundation/definition"
	metadatasdk "github.com/domainry/domainry-metadata-sdk"
	recordmodel "github.com/domainry/domainry-runtime/runtime/domain/record/model"
	recordvalidation "github.com/domainry/domainry-runtime/runtime/domain/record/validation"
	transactionmodel "github.com/domainry/domainry-runtime/runtime/domain/transaction/model"
)

// ReadDictionary resolves a currently published installation definition.
// The allowed object comes from the publisher, never from an HTTP payload.
// Using the owning transaction also avoids a second connection on SQLite.
func (r RecordStore) ReadDictionary(ctx context.Context, objectKey, key string) (recordmodel.RecordDictionary, error) {
	var empty recordmodel.RecordDictionary
	if r.store == nil || r.store.Metadata() == nil || r.store.Metadata().Definitions() == nil {
		return empty, apperror.New(apperror.KindInternal, "backend.dictionary.unavailable", nil, nil)
	}
	if tx := actionExecutionTransaction(ctx); tx != nil {
		ctx = shareddefinition.WithExecutor(ctx, tx)
	}
	def, found, err := r.store.Metadata().Definitions().Get(ctx, metadatasdk.DefinitionOwnerMetadata, "dictionary", key)
	if err != nil {
		return empty, apperror.New(apperror.KindInternal, "backend.dictionary.unavailable", err, nil)
	}
	if !found || objectKey == "" || def.ObjectKey != objectKey || def.ResourceKey != key {
		return empty, apperror.New(apperror.KindForbidden, "backend.dictionary.denied", nil, nil)
	}
	return publishedChoices(def)
}

func publishedChoices(def metadatasdk.Definition) (recordmodel.RecordDictionary, error) {
	var dict metadatasdk.Dictionary
	invalid := func() (recordmodel.RecordDictionary, error) {
		return recordmodel.RecordDictionary{}, apperror.New(apperror.KindInternal, "backend.dictionary.invalid_definition", nil, nil)
	}
	if json.Unmarshal(def.Payload, &dict) != nil || dict.Key != def.ResourceKey {
		return invalid()
	}
	choices := make([]recordmodel.DictionaryChoice, 0, len(dict.Items))
	byKey := make(map[string]int)
	for _, item := range dict.Items {
		if item.Locale != "" {
			continue
		}
		if _, duplicate := byKey[item.Key]; duplicate || item.Key == "" || strings.TrimSpace(item.Key) != item.Key {
			return invalid()
		}
		c := recordmodel.DictionaryChoice{Code: item.Key, Label: strings.TrimSpace(item.Label), Order: item.SortOrder, Active: item.Status == "" || item.Status == "active", Labels: map[string]string{}}
		for tag, labels := range item.I18n {
			if label := strings.TrimSpace(labels["label"]); label != "" {
				locale, err := recordmodel.RecordContentLocale(tag)
				if err != nil || c.Labels[locale] != "" {
					return invalid()
				}
				c.Labels[locale] = label
			}
		}
		byKey[c.Code] = len(choices)
		choices = append(choices, c)
	}
	for _, item := range dict.Items {
		if item.Locale == "" {
			continue
		}
		i, found := byKey[item.Key]
		locale, err := recordmodel.RecordContentLocale(item.Locale)
		if !found || err != nil || choices[i].Labels[locale] != "" {
			return invalid()
		}
		choices[i].Labels[locale] = strings.TrimSpace(item.Label)
	}
	return recordmodel.NewRecordDictionary(choices), nil
}

// Compare with the database row rather than a caller-supplied before image.
// A plan built while an option was active cannot reintroduce it after disable.
func (d *transactionDictionaries) checkWrite(ctx context.Context, tx TransactionExecutor, tenantID string, commit transactionmodel.RecordMutationCommit, op string) error {
	if op == "delete" || !recordmodel.HasDictionary(commit.Object) {
		return nil
	}
	ctx = WithActionExecutionTransaction(ctx, tx)
	var before map[string]any
	if op == "update" || op == "restore" {
		old, found, err := d.store.GetRecord(ctx, tenantID, commit.Object, commit.Record.RecordID)
		if err != nil {
			return err
		}
		if found {
			before = old.Data
		}
	}
	return recordvalidation.ValidateDictionaryChanges(ctx, d, commit.Object, before, commit.Record.Data)
}

// A batch uses a fresh Metadata view inside the write transaction. Nothing
// observed during import preview or planning can seed this map.
type transactionDictionaries struct {
	store  RecordStore
	loaded map[[2]string]recordmodel.RecordDictionary
}

func (d *transactionDictionaries) ReadDictionary(ctx context.Context, object, key string) (recordmodel.RecordDictionary, error) {
	if d.loaded == nil {
		d.loaded = make(map[[2]string]recordmodel.RecordDictionary)
	}
	binding := [2]string{object, key}
	if dict, ok := d.loaded[binding]; ok {
		return dict, nil
	}
	dict, err := d.store.ReadDictionary(ctx, object, key)
	if err == nil {
		d.loaded[binding] = dict
	}
	return dict, err
}
