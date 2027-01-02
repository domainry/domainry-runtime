package projection

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	appschemamodel "github.com/domainry/domainry-runtime/runtime/domain/appschema/model"
)

type ResourceID struct {
	Type string `json:"resource_type"`
	Key  string `json:"resource_key"`
}

type ResourceSource struct {
	ResourceID
	Label         string `json:"label"`
	Owner         string `json:"owner"`
	ObjectKey     string `json:"object_key,omitempty"`
	SourceKind    string `json:"source_kind"`
	SourceID      string `json:"source_id"`
	SchemaVersion string `json:"schema_version"`
	SchemaHash    string `json:"schema_hash"`
}

type ReferenceEdge struct {
	FromType string `json:"from_type"`
	FromKey  string `json:"from_key"`
	ToType   string `json:"to_type"`
	ToKey    string `json:"to_key"`
	Kind     string `json:"kind"`
	Path     string `json:"path"`
}

type ReferenceGraph struct {
	Nodes []ResourceSource `json:"nodes"`
	Edges []ReferenceEdge  `json:"edges"`
	Hash  string           `json:"graph_hash"`
}

type ReferenceImpact struct {
	ResourceID
	Hash               string          `json:"graph_hash"`
	DirectConsumers    []ReferenceEdge `json:"direct_consumers"`
	DirectDependencies []ReferenceEdge `json:"direct_dependencies"`
	IndirectConsumers  []ReferenceEdge `json:"indirect_consumers"`
	DeletionBlocked    bool            `json:"deletion_blocked"`
}

// ResourceSources reports the origin of the visible projection. It does not
// infer a file path, publication version or author from a schema version.
func ResourceSources(schema appschemamodel.ApplicationSchemaSnapshot) []ResourceSource {
	nodes := []ResourceSource{}
	add := func(kind, key, label, owner, object string) {
		sourceKind := "project"
		if kind == "object" {
			sourceKind = "project_model"
		}
		nodes = append(nodes, ResourceSource{
			ResourceID: ResourceID{kind, key}, Label: label, Owner: owner, ObjectKey: object,
			SourceKind: sourceKind, SourceID: schema.ProjectKey, SchemaVersion: schema.SchemaVersion, SchemaHash: schema.SchemaHash,
		})
	}
	for _, object := range schema.Objects {
		add("object", object.Key, object.Name, "metadata", object.Key)
	}
	for _, action := range schema.Actions {
		add("action", action.Key, action.Label, "runtime", action.ObjectKey)
	}
	for _, flow := range schema.Workflows {
		object := ""
		if flow.TriggerContract != nil {
			object = flow.TriggerContract.ObjectKey
		}
		add("workflow", flow.Key, flow.Name, "workflows", object)
	}
	for _, rule := range schema.AutomationRules {
		add("automation_rule", rule.Key, rule.Name, "automation", rule.ObjectKey)
	}
	for _, dictionary := range schema.Dictionaries {
		add("dictionary", dictionary.Key, dictionary.Name, "metadata", "")
	}
	for _, agent := range schema.Agents {
		add("agent", agent.Key, agent.Name, "agent", "")
	}
	visibleObjects := make(map[string]bool, len(schema.Objects))
	for _, object := range schema.Objects {
		visibleObjects[object.Key] = true
	}
	for index, node := range nodes {
		if !visibleObjects[node.ObjectKey] {
			nodes[index].ObjectKey = ""
		}
	}
	return nodes
}

// BuildReferenceGraph accepts only a principal-scoped snapshot. References
// to filtered resources must not create placeholder nodes or disclose keys.
func BuildReferenceGraph(schema appschemamodel.ApplicationSchemaSnapshot) ReferenceGraph {
	graph := ReferenceGraph{Nodes: ResourceSources(schema), Edges: []ReferenceEdge{}}
	visible := make(map[ResourceID]bool, len(graph.Nodes))
	for _, node := range graph.Nodes {
		visible[node.ResourceID] = true
	}
	add := func(from, to ResourceID, kind, path string) {
		if visible[from] && visible[to] && to.Key != "" {
			graph.Edges = append(graph.Edges, ReferenceEdge{from.Type, from.Key, to.Type, to.Key, kind, path})
		}
	}
	for _, object := range schema.Objects {
		for _, field := range object.Fields {
			if field.Type == "relation" || field.Type == "reference" {
				add(ResourceID{"object", object.Key}, ResourceID{"object", field.Validation.Target}, "relation", "fields."+field.Key)
			}
			if key := generatedFieldDictionaryKey(field); key != "" {
				add(ResourceID{"object", object.Key}, ResourceID{"dictionary", key}, "dictionary", "fields."+field.Key)
			}
		}
	}
	for _, action := range schema.Actions {
		add(ResourceID{"action", action.Key}, ResourceID{"object", action.ObjectKey}, "object", "object_key")
	}
	for _, rule := range schema.AutomationRules {
		from := ResourceID{"automation_rule", rule.Key}
		add(from, ResourceID{"object", rule.ObjectKey}, "trigger", "object_key")
		for _, instruction := range rule.Instructions {
			path := "instructions." + instruction.Key + ".config."
			switch instruction.Type {
			case "invoke_business_action":
				key, _ := instruction.Config["action_key"].(string)
				add(from, ResourceID{"action", key}, instruction.Type, path+"action_key")
			case "start_workflow", "request_human_review":
				key, _ := instruction.Config["workflow_key"].(string)
				add(from, ResourceID{"workflow", key}, instruction.Type, path+"workflow_key")
			}
		}
	}
	for _, flow := range schema.Workflows {
		from := ResourceID{"workflow", flow.Key}
		if trigger := flow.TriggerContract; trigger != nil {
			add(from, ResourceID{"object", trigger.ObjectKey}, "trigger", "trigger_contract.object_key")
			for i, key := range trigger.ObjectKeys {
				add(from, ResourceID{"object", key}, "trigger", fmt.Sprintf("trigger_contract.object_keys[%d]", i))
			}
		}
		if action := flow.ActionContract; action != nil {
			add(from, ResourceID{"action", action.ActionKey}, "action", "action_contract.action_key")
			add(from, ResourceID{"object", action.ObjectKey}, "object", "action_contract.object_key")
		}
		if flow.Graph == nil {
			continue
		}
		for _, node := range flow.Graph.Nodes {
			if node.Contract == nil || node.Contract.Action == nil {
				continue
			}
			action := node.Contract.Action
			path := "graph.nodes." + node.ID + ".contract.action."
			add(from, ResourceID{"action", action.ActionKey}, "action", path+"action_key")
			add(from, ResourceID{"object", action.ObjectKey}, "object", path+"object_key")
		}
	}
	// All fields in the projection are strings or slices of string records.
	data, _ := json.Marshal(graph)
	hash := sha256.Sum256(data)
	graph.Hash = hex.EncodeToString(hash[:])
	return graph
}

// Impact traverses incoming edges breadth first. A cycle cannot turn the
// starting resource or a direct consumer into its own indirect consumer.
func (g ReferenceGraph) Impact(target ResourceID) ReferenceImpact {
	impact := ReferenceImpact{ResourceID: target, Hash: g.Hash,
		DirectConsumers: []ReferenceEdge{}, DirectDependencies: []ReferenceEdge{}, IndirectConsumers: []ReferenceEdge{}}
	incoming := make(map[ResourceID][]ReferenceEdge)
	for _, edge := range g.Edges {
		from, to := ResourceID{edge.FromType, edge.FromKey}, ResourceID{edge.ToType, edge.ToKey}
		incoming[to] = append(incoming[to], edge)
		if from == target {
			impact.DirectDependencies = append(impact.DirectDependencies, edge)
		}
		if to == target {
			impact.DirectConsumers = append(impact.DirectConsumers, edge)
		}
	}
	impact.DeletionBlocked = len(impact.DirectConsumers) > 0
	seen := map[ResourceID]bool{target: true}
	queue := []ResourceID{target}
	for len(queue) != 0 {
		current := queue[0]
		queue = queue[1:]
		for _, edge := range incoming[current] {
			next := ResourceID{edge.FromType, edge.FromKey}
			if seen[next] {
				continue
			}
			seen[next] = true
			if current != target {
				impact.IndirectConsumers = append(impact.IndirectConsumers, edge)
			}
			queue = append(queue, next)
		}
	}
	return impact
}
