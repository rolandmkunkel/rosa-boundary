package rta

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/cli-runtime/pkg/printers"

	"github.com/spf13/cobra"
)

func outputFormat(cmd *cobra.Command) string {
	return fromFlag(cmd, "output")
}

func isJSON(cmd *cobra.Command) bool {
	return outputFormat(cmd) == "json"
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

// writeFormatted prints kube resources as a NAME/AGE table via the same
// printer kubectl uses for default output: objects without a server-side
// Table representation fall back to the NAME/AGE handler, and lists print
// one row per item. PrintObj wraps w in kubectl's tabwriter
// (GetNewTabWriter) for identical column alignment. Non-kube payloads keep
// JSON.
func writeFormatted(w io.Writer, v any) error {
	obj, ok := kubeObject(v)
	if !ok {
		return writeJSON(w, v)
	}

	printer := printers.NewTablePrinter(printers.PrintOptions{})
	return printer.PrintObj(obj, w)
}

// yamlPrinter owns the YAMLPrinter instance across calls: the '---'
// separator between documents comes from the printer's internal print
// count, so a fresh printer per call would let documents from consecutive
// calls merge ambiguously.
type yamlPrinter struct {
	printer *printers.YAMLPrinter
}

func newYAMLPrinter() *yamlPrinter {
	return &yamlPrinter{printer: &printers.YAMLPrinter{}}
}

// print writes v as YAML documents, one per kube object, '---' separated by
// the printer. A resource slice is printed item by item — the List envelope
// that helps the table printer iterate would otherwise surface as a
// kind: List document. A payload that is not kube objects at all (e.g. AWS
// SDK shapes) keeps JSON as a whole: converting it would invent a resource
// shape the API never declared, and itemizing would turn the JSON array
// into N concatenated documents.
func (p *yamlPrinter) print(w io.Writer, v any) error {
	if items, ok := v.([]map[string]any); ok {
		for _, item := range items {
			if !isKubeObject(item) {
				return writeJSON(w, v)
			}
		}
		for _, item := range items {
			obj, ok := kubeObject(item)
			if !ok {
				return writeJSON(w, v)
			}
			if err := p.printer.PrintObj(obj, w); err != nil {
				return err
			}
		}
		return nil
	}
	obj, ok := kubeObject(v)
	if !ok {
		return writeJSON(w, v)
	}
	return p.printer.PrintObj(obj, w)
}

func writeYAML(w io.Writer, v any) error {
	return newYAMLPrinter().print(w, v)
}

// writeResources is tail's format-aware variant: executionTail has no
// cobra.Command, so it carries the -o value and its yamlPrinter on the
// struct. JSON is handled in result() before this point.
func (t *executionTail) writeResources(w io.Writer, v any) error {
	switch t.format {
	case "table":
		return writeFormatted(w, v)
	case "json":
		return writeJSON(w, v)
	default:
		printer := t.yaml
		if printer == nil {
			printer = newYAMLPrinter()
		}
		return printer.print(w, v)
	}
}

// writeResources renders kube action results for a human: YAML documents
// (oc get -o yaml) by default, a NAME/AGE table with -o table. JSON is
// handled before this point, so machine formats never mix into human output.
func writeResources(cmd *cobra.Command, w io.Writer, v any) error {
	switch outputFormat(cmd) {
	case "table":
		return writeFormatted(w, v)
	default:
		return writeYAML(w, v)
	}
}

// kubeObject decodes v into a runtime object printable as a Kubernetes
// resource: a map carrying a kind, or an array of such maps wrapped in a
// List envelope so the printer iterates it. Anything else returns false so
// the caller falls back to plain JSON; per-item kinds are required because
// the table printer has no server to inherit them from.
func kubeObject(v any) (runtime.Object, bool) {
	var envelope any
	switch value := v.(type) {
	case []map[string]any:
		for _, item := range value {
			if !isKubeObject(item) {
				return nil, false
			}
		}
		envelope = map[string]any{"kind": "List", "items": value}
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, false
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil || !isKubeObject(m) {
			return nil, false
		}
		envelope = m
	}

	data, err := json.Marshal(envelope)
	if err != nil {
		return nil, false
	}
	// Decode any JSON Kubernetes object: unstructured keeps whatever kind
	// the payload declares, no scheme/registration needed.
	obj, _, err := unstructured.UnstructuredJSONScheme.Decode(data, nil, nil)
	if err != nil {
		return nil, false
	}
	return obj, true
}

func isKubeObject(m map[string]any) bool {
	kind, ok := m["kind"].(string)
	return ok && kind != ""
}

func writeTable(w io.Writer, headers []string, rows [][]string) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, strings.Join(headers, "\t"))
	for _, row := range rows {
		fmt.Fprintln(tw, strings.Join(row, "\t"))
	}
	return tw.Flush()
}

func writeEmptyList(w io.Writer, resource string, filters map[string]string) error {
	msg := "No " + resource + " found"
	parts := make([]string, 0, len(filters))
	for k, v := range filters {
		if v != "" {
			parts = append(parts, k+" "+v)
		}
	}
	if len(parts) > 0 {
		msg += " matching " + strings.Join(parts, ", ")
	}
	_, err := fmt.Fprintln(w, msg+".")
	return err
}

func writeEmptyJSON(w io.Writer) error {
	_, err := fmt.Fprintln(w, "[]")
	return err
}

// handleJSONOutputAndEmptyLists handles JSON output and empty results for list commands.
func handleJSONOutputAndEmptyLists(cmd *cobra.Command, items any, count int, resource string, filters map[string]string) (bool, error) {
	if isJSON(cmd) {
		if count == 0 {
			return true, writeEmptyJSON(cmd.OutOrStdout())
		}
		return true, writeJSON(cmd.OutOrStdout(), items)
	}
	if count == 0 {
		return true, writeEmptyList(cmd.OutOrStdout(), resource, filters)
	}
	return false, nil
}
