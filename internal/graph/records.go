package graph

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strings"
)

// EventRecord is one timeline event read back from a rendered SVG's embedded
// graph-data. JSON and Seq are exactly what the page shows for Inspect / Copy
// JSON and for the frame sequence number.
type EventRecord struct {
	File  int
	Scope string
	Seq   string
	JSON  string
}

// EventRecords decodes the <script id="graph-data"> block of a rendered SVG.
// It reads the bytes Render returned, never the input evidence, so a caller can
// prove what the serialized model really carries.
func EventRecords(svg []byte) ([]EventRecord, error) {
	model, err := decodeGraphModel(svg)
	if err != nil {
		return nil, err
	}
	var records []EventRecord
	for fileIndex, file := range model.Files {
		for _, scope := range file.Scopes {
			for _, event := range scope.Events {
				records = append(records, EventRecord{File: fileIndex, Scope: scope.ID, Seq: event.Seq, JSON: event.JSON})
			}
		}
	}
	return records, nil
}

func decodeGraphModel(svg []byte) (graphModel, error) {
	decoder := xml.NewDecoder(bytes.NewReader(svg))
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return graphModel{}, errors.New("graph-data script missing")
		}
		if err != nil {
			return graphModel{}, fmt.Errorf("invalid SVG: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "script" {
			continue
		}
		id := ""
		for _, attr := range start.Attr {
			if attr.Name.Local == "id" {
				id = attr.Value
			}
		}
		if id != "graph-data" {
			continue
		}
		var raw strings.Builder
		for {
			token, err = decoder.Token()
			if err != nil {
				return graphModel{}, fmt.Errorf("invalid SVG: %w", err)
			}
			if end, ok := token.(xml.EndElement); ok && end.Name.Local == "script" {
				break
			}
			if text, ok := token.(xml.CharData); ok {
				raw.Write([]byte(text))
			}
		}
		var model graphModel
		if err := json.Unmarshal([]byte(raw.String()), &model); err != nil {
			return graphModel{}, fmt.Errorf("decode graph data: %w", err)
		}
		return model, nil
	}
}
