package consume

import (
	"encoding/json"
	"testing"
)

func TestWhenNoInliningNeeded(t *testing.T) {
	original := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : "string"
			}
		]
	}
	`

	assert(t, original, original, make(map[string]any))
}

func TestOneLevelInlining(t *testing.T) {
	referenceMap := map[string]any{
		"demo.model.MyComplex": mustParse(`
		{
			"type": "record",
			"name": "MyComplex",
			"namespace": "demo.model",
			"fields": [
				{
					"name" : "complex1",
					"type" : "string"
				}
			]
		}
			`),
	}

	original := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : "string"
			},
			{
				"name" : "field2",
				"type" : "MyComplex"
			}
		]
	}
	`
	expected := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : "string"
			},
			{
				"name" : "field2",
				"type" : {
					"type": "record",
					"name": "MyComplex",
					"namespace": "demo.model",
					"fields": [
						{
							"name" : "complex1",
							"type" : "string"
						}
					]
				}
			}
		]
	}
  `

	assert(t, original, expected, referenceMap)
}

func TestMultiLevelInlining(t *testing.T) {
	referenceMap := map[string]any{
		"demo.model.MyComplex1": mustParse(`
				{
					"type": "record",
					"name": "MyComplex1",
					"namespace": "demo.model",
					"fields": [
						{
							"name" : "complex1",
							"type" : ["null", "MyComplex2"]
						}
					]
				}
			`),
		"demo.model.MyComplex2": mustParse(`
		{
			"type": "record",
			"name": "MyComplex2",
			"namespace": "demo.model",
			"fields": [
				{
					"name" : "complex2",
					"type" : "string"
				}
			]
		}
			`),
	}

	original := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : "string"
			},
			{
				"name" : "field2",
				"type" : "MyComplex1"
			}
		]
	}
	`

	expected := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : "string"
			},
			{
				"name" : "field2",
				"type" : {
					"type": "record",
					"name": "MyComplex1",
					"namespace": "demo.model",
					"fields": [
						{
							"name" : "complex1",
							"type" : ["null", {
								"type": "record",
								"name": "MyComplex2",
								"namespace": "demo.model",
								"fields": [
									{
										"name" : "complex2",
										"type" : "string"
									}
								]
							}]
						}
					]
				}
			}
		]
	}
  `

	assert(t, original, expected, referenceMap)
}

func TestInliningIsDoneOnlyOnce(t *testing.T) {
	referenceMap := map[string]any{
		"demo.model.MyComplex": mustParse(`
		{
			"type": "record",
			"name": "MyComplex",
			"namespace": "demo.model",
			"fields": [
				{
					"name" : "complex1",
					"type" : "string"
				}
			]
		}
			`),
	}

	original := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : "MyComplex"
			},
			{
				"name" : "field2",
				"type" : "MyComplex"
			}
		]
	}
	`
	expected := `
	{
		"type": "record",
		"name": "RootType",
		"namespace": "demo.model",
		"fields": [
			{
				"name" : "field1",
				"type" : {
					"type": "record",
					"name": "MyComplex",
					"namespace": "demo.model",
					"fields": [
						{
							"name" : "complex1",
							"type" : "string"
						}
					]
				}
			},
			{
				"name" : "field2",
				"type" : "MyComplex"
			}
		]
	}
  `

	assert(t, original, expected, referenceMap)
}

func assert(t *testing.T, original, expected string, referenceMap map[string]any) {
	inlinedNames := map[string]bool{}
	actual, err := inlineReferencesString(original, referenceMap, inlinedNames)
	if err != nil {
		t.Errorf("Unexpected Error: %v", err)
		return
	}

	isSame, err := isSameSchema(expected, actual)

	if err != nil {
		t.Errorf("Non-Json schema encountered, error: %v", err)
		return
	}

	if !isSame {
		t.Errorf("Schemas Unequal, expected: %s\n and actual: \n%s\n", expected, actual)
		return
	}
}

func mustParse(schema string) any {
	var schemaJson any
	if err := json.Unmarshal([]byte(schema), &schemaJson); err != nil {
		panic(err)
	}

	return schemaJson
}

func normalise(schema string) (string, error) {
	var schemaJson any
	if err := json.Unmarshal([]byte(schema), &schemaJson); err != nil {
		return "", err
	}

	jsonBytes, err := json.MarshalIndent(schemaJson, "", "  ")
	if err != nil {
		return "", err
	}

	return string(jsonBytes), nil
}

func isSameSchema(schema1, schema2 string) (bool, error) {
	s1, err := normalise(schema1)
	if err != nil {
		return false, err
	}
	s2, err := normalise(schema2)
	if err != nil {
		return false, err
	}

	return s1 == s2, nil
}
