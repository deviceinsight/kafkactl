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

// maybeResolveSchemaReferences builds a single self-contained Avro schema string by inlining schema references if any
func (deserializer *AvroMessageDeserializer) maybeResolveSchemaReferences(schema *srclient.Schema) (string, error) {
	visited := make(map[string]bool)
	referenceMap := make(map[string]any)

	err := deserializer.resolveReferences(schema, "", visited, referenceMap)
	if err != nil {
		return "", err
	}

	inlinedNames := make(map[string]bool)
	resolvedSchemaString, err := inlineReferencesString(schema.Schema(), referenceMap, inlinedNames)
	if err != nil {
		return "", err
	}

	return resolvedSchemaString, nil
}

// resolveReferences recursively fetches all referenced schemas
func (deserializer *AvroMessageDeserializer) resolveReferences(
	schema *srclient.Schema,
	subjectVerion string,
	visited map[string]bool,
	referenceMap map[string]any,
) error {

	if visited[subjectVerion] {
		return nil
	}
	visited[subjectVerion] = true

	for _, ref := range schema.References() {
		refSchema, err := deserializer.registry.GetSchemaByVersion(ref.Subject, ref.Version)
		if err != nil {
			return err
		}

		subjectVerion := fmt.Sprintf("%s:%d", ref.Subject, ref.Version)
		err = deserializer.resolveReferences(refSchema, subjectVerion, visited, referenceMap)
		if err != nil {
			return err
		}

		var parsedChild any
		if err := json.Unmarshal([]byte(refSchema.Schema()), &parsedChild); err != nil {
			return fmt.Errorf("failed parsing child schema %s: %w", ref.Name, err)
		}

		referenceMap[ref.Name] = parsedChild
	}

	return nil
}
