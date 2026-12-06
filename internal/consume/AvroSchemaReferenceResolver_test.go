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

	claim(t, original, original, make(map[string]any))
}

func TestOneLevelInliningWithNamespace(t *testing.T) {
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

	claim(t, original, expected, referenceMap)
}

func TestOneLevelInliningWithoutNamespace(t *testing.T) {
	referenceMap := map[string]any{
		"MyComplex": mustParse(`
		{
			"type": "record",
			"name": "MyComplex",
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

	claim(t, original, expected, referenceMap)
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

	claim(t, original, expected, referenceMap)
}

func TestInliningSelfReference(t *testing.T) {
	referenceMap := map[string]any{}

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
				"type" : ["null", "RootType"]
			}
		]
	}
	`
	expected := original

	claim(t, original, expected, referenceMap)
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

	claim(t, original, expected, referenceMap)
}

func TestInliningIsDoneOnlyOnceEvenIfSecondOccuranceIsNamespaced(t *testing.T) {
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
				"type" : "demo.model.MyComplex"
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
				"type" : "demo.model.MyComplex"
			}
		]
	}
  `

	claim(t, original, expected, referenceMap)
}

func claim(t *testing.T, original, expected string, referenceMap map[string]any) {
	actual, err := inlineAllReferences(original, referenceMap)
	if err != nil {
		t.Errorf("unexpected error when inlining references: %v", err)
		return
	}

	isSame, err := isSameSchema(expected, actual)

	if err != nil {
		t.Errorf("error encountered when inspecting schemas from test: %v", err)
		return
	}

	if !isSame {
		t.Errorf("schemas unequal, expected: %s\n and actual: \n%s\n", expected, actual)
		return
	}
}

func mustParse(schema string) any {
	var schemaJSON any
	if err := json.Unmarshal([]byte(schema), &schemaJSON); err != nil {
		panic(err)
	}

	return schemaJSON
}

func normalise(schema string) (string, error) {
	var schemaJSON any
	if err := json.Unmarshal([]byte(schema), &schemaJSON); err != nil {
		return "", err
	}

	jsonBytes, err := json.MarshalIndent(schemaJSON, "", "  ")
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
