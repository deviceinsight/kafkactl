package consume

import (
	"encoding/json"
	"fmt"

	"github.com/IBM/sarama"
	"github.com/deviceinsight/kafkactl/v5/internal"
	"github.com/deviceinsight/kafkactl/v5/internal/helpers/avro"
	"github.com/deviceinsight/kafkactl/v5/internal/output"
	"github.com/pkg/errors"
	"github.com/riferrei/srclient"
)

type AvroMessageDeserializer struct {
	topic     string
	jsonCodec avro.JSONCodec
	registry  *internal.CachingSchemaRegistry
}

func (deserializer *AvroMessageDeserializer) canDeserialize(consumerMsg *sarama.ConsumerMessage, data []byte) bool {
	schemaID, err := deserializer.registry.ExtractSchemaID(data)

	if err == nil {
		schema, schemaErr := deserializer.registry.GetSchema(schemaID)
		if schemaErr != nil {
			output.Debugf("schema not found. id=%d partition=%d, offset=%d error=%v", schemaID,
				consumerMsg.Partition, consumerMsg.Offset, schemaErr)
			return false
		}
		isAvroSchema := schema.SchemaType() == nil || *schema.SchemaType() == srclient.Avro
		return isAvroSchema
	}

	output.Debugf("failed to extract schema id. partition=%d, offset=%d error=%v", consumerMsg.Partition,
		consumerMsg.Offset, err)
	return false
}

func (deserializer *AvroMessageDeserializer) CanDeserializeKey(consumerMsg *sarama.ConsumerMessage,
	flags Flags,
) bool {
	return flags.KeyProtoType == "" && deserializer.canDeserialize(consumerMsg, consumerMsg.Key)
}

func (deserializer *AvroMessageDeserializer) CanDeserializeValue(consumerMsg *sarama.ConsumerMessage,
	flags Flags,
) bool {
	return flags.ValueProtoType == "" && deserializer.canDeserialize(consumerMsg, consumerMsg.Value)
}

func (deserializer *AvroMessageDeserializer) deserialize(data []byte) (*DeserializedData, error) {
	schemaID, err := deserializer.registry.ExtractSchemaID(data)
	if err != nil {
		return nil, err
	}

	schema, err := deserializer.registry.GetSchema(schemaID)
	if err != nil {
		return nil, err
	}

	payload := deserializer.registry.ExtractPayload(data)

	resolvedSchemaString, err := deserializer.maybeResolveSchemaReferences(schema)
	if err != nil {
		return nil, errors.Wrap(err, "failed to resolve schema references")
	}

	avroCodec, err := avro.CompileCodec(resolvedSchemaString, deserializer.jsonCodec)
	if err != nil {
		return nil, errors.Wrap(err, "failed to initialize avro codec")
	}

	output.Debugf("decode with avro schema id=%d codec=%s", schemaID, deserializer.jsonCodec)

	native, _, err := avroCodec.NativeFromBinary(payload)
	if err != nil {
		return nil, &DeserializationError{errors.Wrap(err, "failed to parse avro data")}
	}

	textual, err := avroCodec.TextualFromNative(nil, native)
	if err != nil {
		return nil, errors.Wrap(err, "failed to convert data to avro data")
	}

	return &DeserializedData{schema: schema.Schema(), schemaID: &schemaID, data: textual}, nil
}

func (deserializer *AvroMessageDeserializer) DeserializeKey(consumerMsg *sarama.ConsumerMessage) (*DeserializedData, error) {
	output.Debugf("deserialize key with AvroMessageDeserializer")
	return deserializer.deserialize(consumerMsg.Key)
}

func (deserializer *AvroMessageDeserializer) DeserializeValue(consumerMsg *sarama.ConsumerMessage) (*DeserializedData, error) {
	output.Debugf("deserialize value with AvroMessageDeserializer")
	return deserializer.deserialize(consumerMsg.Value)
}

// maybeResolveSchemaReferences builds a single self-contained Avro schema string by inlining schema references if any.
// Parameter schema is the root schema which potentially has references yet to be resolved.
func (deserializer *AvroMessageDeserializer) maybeResolveSchemaReferences(schema *srclient.Schema) (string, error) {
	if len(schema.References()) == 0 {
		return schema.Schema(), nil
	}

	referenceMap, err := deserializer.resolveAllReferences(schema)
	if err != nil {
		return "", err
	}

	resolvedSchemaString, err := inlineAllReferences(schema.Schema(), referenceMap)
	if err != nil {
		return "", err
	}

	return resolvedSchemaString, nil
}

// resolveAllReferences fetches all referenced schemas and returns them as a reference map keyed
// by type name (e.g. com.demo.model.MyComplex), value is parsed json object of that avro schema.
func (deserializer *AvroMessageDeserializer) resolveAllReferences(schema *srclient.Schema) (map[string]any, error) {
	referenceMap := make(map[string]any)

	err := deserializer.resolveReferences(schema, "", referenceMap)
	if err != nil {
		return nil, err
	}

	return referenceMap, nil
}

// resolveReferences recursively fetches all referenced schemas and put results into referenceMap.
// It also avoids repeating schema fetching for a type name (indicated by refName) already fetched.
func (deserializer *AvroMessageDeserializer) resolveReferences(
	schema *srclient.Schema,
	refName string,
	referenceMap map[string]any,
) error {
	if referenceMap[refName] != nil {
		return nil
	}

	for _, ref := range schema.References() {
		refSchema, err := deserializer.registry.GetSchemaByVersion(ref.Subject, ref.Version)
		if err != nil {
			return err
		}

		err = deserializer.resolveReferences(refSchema, ref.Name, referenceMap)
		if err != nil {
			return err
		}

		var parsedChild any
		if err := json.Unmarshal([]byte(refSchema.Schema()), &parsedChild); err != nil {
			return errors.Wrap(err, fmt.Sprintf("failed parsing schema referenced by name: %s", ref.Name))
		}

		referenceMap[ref.Name] = parsedChild
	}

	return nil
}
