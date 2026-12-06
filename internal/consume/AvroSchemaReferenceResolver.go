package consume

import (
	"encoding/json"
	"fmt"
	"strings"
)

var builtInTypes = map[string]bool{
	"null":    true,
	"boolean": true,
	"int":     true,
	"long":    true,
	"float":   true,
	"double":  true,
	"bytes":   true,
	"string":  true,
	"record":  true,
	"enum":    true,
	"array":   true,
	"map":     true,
	"union":   true,
	"fixed":   true,
}

const _map = "map"
const _values = "values"
const _array = "array"
const _items = "items"
const _record = "record"
const _fields = "fields"
const _type = "type"
const _namespace = "namespace"

/*
		applyTypeInlining replaces custom type names with their full definition so that the schema becomes
		self-contained and can be used to decode avro messages. For example, a schema (before inlining):

	  {"name": "complex", "type": "MyComplex"},
	  {"name": "nextComplex", "type": ["null", "MyComplex"]}
	  {
	    "type": "map",
	    "values" : "MyComplex",
	    "default": {}
	  }
	  {
	    "type": "array",
	    "items" : "MyComplex",
	    "default": []
	  }
*/
func applyTypeInlining(namespace string, node, parent, index any, referenceMap map[string]any, inlinedNames map[string]bool) {
	if parent == nil {
		return
	}

	switch typeName := node.(type) {
	case string:
		if builtInTypes[typeName] {
			return
		}

		key := typeName
		if !strings.Contains(typeName, ".") && namespace != "" {
			// prefix with namesapce when it is simple type name
			key = fmt.Sprintf("%s.%s", namespace, typeName)
		}

		if def, exists := referenceMap[key]; exists && !inlinedNames[key] {
			inlineReferences("", def, nil, nil, referenceMap, inlinedNames)

			if parentMap, ok := parent.(map[string]any); ok {
				parentMap[index.(string)] = def
			} else if parentArray, ok := parent.([]any); ok {
				parentArray[index.(int)] = def
			}

			// use fully qualified type name as key
			inlinedNames[key] = true
			return
		}
	}
}

// inlineReferences recursively replaces custom type names found in reference map with inlined definitions
func inlineReferences(namespace string, currentNode, parentNode, index any, referenceMap map[string]any, inlinedNames map[string]bool) {
	switch v := currentNode.(type) {
	case string:
		applyTypeInlining(namespace, v, parentNode, index, referenceMap, inlinedNames)
	case map[string]any:
		nsFromCurrentNode := extractNamespace(v)
		if nsFromCurrentNode != "" {
			namespace = nsFromCurrentNode
		}

		if mapValues := extractSubNodeByType(v, _map, _values); mapValues != nil {
			inlineReferences(namespace, mapValues, currentNode, _values, referenceMap, inlinedNames)
		} else if arrayItems := extractSubNodeByType(v, _array, _items); arrayItems != nil {
			inlineReferences(namespace, arrayItems, currentNode, _items, referenceMap, inlinedNames)
		} else if recordFields := extractSubNodeByType(v, _record, _fields); recordFields != nil {
			inlineReferences(namespace, recordFields, currentNode, _fields, referenceMap, inlinedNames)
		} else if typeValue, ok := v[_type]; ok {
			inlineReferences(namespace, typeValue, currentNode, _type, referenceMap, inlinedNames)
		}
	case []any:
		for idx, item := range v {
			inlineReferences(namespace, item, currentNode, idx, referenceMap, inlinedNames)
		}
	}
}

// inlineAllReferences is the wrapper of inlineReferences but accepts string schema input rather than parsed json object
func inlineAllReferences(schema string, referenceMap map[string]any) (string, error) {
	var schemaJSON any
	if err := json.Unmarshal([]byte(schema), &schemaJSON); err != nil {
		return "", err
	}

	inlineReferences("", schemaJSON, nil, nil, referenceMap, map[string]bool{})
	jsonBytes, err := json.Marshal(schemaJSON)
	if err != nil {
		return "", err
	}

	return string(jsonBytes), nil
}

// extractSubNodeByType extracts value of "type" field from input node
func extractSubNodeByType(node map[string]any, typ, subName string) any {
	if node[_type] != typ {
		return nil
	}

	if subNode, ok := node[subName]; ok {
		return subNode
	}

	return nil
}

// extractNamespace extracts value of "namespace" field from input node
func extractNamespace(node map[string]any) string {
	if namespace, ok := node[_namespace]; ok {
		return namespace.(string)
	}

	return ""
}
