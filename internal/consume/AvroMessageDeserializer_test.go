package consume

import (
	"fmt"
	"testing"

	"github.com/deviceinsight/kafkactl/v5/internal"
	"github.com/riferrei/srclient"
)

type mockSrClient struct {
	srclient.ISchemaRegistryClient
}

func newTestSchema(schemaString string, references ...srclient.Reference) (*srclient.Schema, error) {
	return srclient.NewSchema(
		1,
		schemaString,
		srclient.Avro,
		1,
		references,
		nil,
		nil,
	)
}

const complex1SchemaString = `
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
}`

const complex2SchemaString = `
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
}`

func (srClient *mockSrClient) GetSchemaByVersion(subject string, version int) (*srclient.Schema, error) {
	subjectVersion := fmt.Sprintf("%s.%d", subject, version)
	switch subjectVersion {
	case "complex1-value.1":
		return newTestSchema(
			complex1SchemaString,
			srclient.Reference{
				Name:    "demo.model.MyComplex2",
				Subject: "complex2-value",
				Version: 2,
			},
		)
	case "complex2-value.2":
		return newTestSchema(complex2SchemaString)
	}

	return nil, fmt.Errorf("unexpected subject version: %s", subjectVersion)
}

func TestFetchingReferenceSchemasAndInlining(t *testing.T) {
	srClient := mockSrClient{}
	registry := internal.CachingSchemaRegistry{
		ISchemaRegistryClient: &srClient,
	}
	deserializer := AvroMessageDeserializer{
		registry: &registry,
	}

	schema, err := newTestSchema(`{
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
		}`,
		srclient.Reference{
			Name:    "demo.model.MyComplex1",
			Subject: "complex1-value",
			Version: 1,
		})
	if err != nil {
		t.Fatalf("expected no error when creating root test schema, got: %v", err)
	}

	resolvedSchemaString, err := deserializer.maybeResolveSchemaReferences(schema)
	if err != nil {
		t.Fatalf("expected no error when resolving schema with references, got: %v", err)
	}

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
	isSame, err := isSameSchema(expected, resolvedSchemaString)

	if err != nil {
		t.Errorf("error encountered when inspecting schemas from test: %v", err)
		return
	}

	if !isSame {
		t.Errorf("schemas unequal, expected: %s\n and actual: \n%s\n", expected, resolvedSchemaString)
		return
	}
}
