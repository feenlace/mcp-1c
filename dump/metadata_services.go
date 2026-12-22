package dump

import (
	"slices"
	"strings"
)

// serviceFields reads the requested scalar fields while reporting unknown structure.
func serviceFields(node *summaryXML, required, other []string, allowChildren bool) (map[string]string, []string) {
	values := map[string]string{}
	warnings := []string{}
	props := node.child("Properties")
	if props == nil || strings.TrimSpace(node.text) != "" {
		warnings = append(warnings, "incomplete or unsupported child node: "+node.name)
	}
	if props != nil {
		if strings.TrimSpace(props.text) != "" {
			warnings = append(warnings, "unsupported "+node.name+" Properties text")
		}
		for _, field := range props.children {
			if slices.Contains(required, field.name) {
				if len(field.children) != 0 || strings.TrimSpace(field.text) == "" {
					warnings = append(warnings, "incomplete or unsupported "+node.name+" property: "+field.name)
				} else {
					values[field.name] = strings.TrimSpace(field.text)
				}
			} else if !slices.Contains(other, field.name) {
				warnings = append(warnings, "unsupported "+node.name+" property: "+field.name)
			}
		}
	}
	for _, field := range required {
		if props == nil || props.child(field) == nil {
			warnings = append(warnings, "incomplete or unsupported "+node.name+" property: "+field)
		}
	}
	for _, child := range node.children {
		if child.name != "Properties" && (!allowChildren || child.name != "ChildObjects") {
			warnings = append(warnings, "unsupported "+node.name+" child node: "+child.name)
		}
	}
	return values, warnings
}

func summaryURLTemplate(node *summaryXML) (MetadataURLTemplate, []string) {
	fields, warnings := serviceFields(node, []string{"Name", "Template"}, []string{"Synonym", "Comment"}, true)
	result := MetadataURLTemplate{Name: fields["Name"], Template: fields["Template"], Methods: []MetadataHTTPMethod{}}
	if children := node.child("ChildObjects"); children != nil {
		if strings.TrimSpace(children.text) != "" {
			warnings = append(warnings, "unsupported URLTemplate ChildObjects text")
		}
		for _, method := range children.children {
			if method.name != "Method" {
				warnings = append(warnings, "unsupported URLTemplate child node: "+method.name)
				continue
			}
			values, extra := serviceFields(method, []string{"Name", "HTTPMethod", "Handler"}, []string{"Synonym", "Comment"}, false)
			result.Methods = append(result.Methods, MetadataHTTPMethod{Name: values["Name"], HTTPMethod: values["HTTPMethod"], Handler: values["Handler"]})
			warnings = append(warnings, extra...)
		}
	}
	return result, warnings
}

func summaryOperation(node *summaryXML) (MetadataOperation, []string) {
	fields, warnings := serviceFields(node, []string{"Name", "ProcedureName"}, []string{"Synonym", "Comment", "XDTOReturningValueType", "Nillable", "Transactioned", "DataLockControlMode"}, true)
	if children := node.child("ChildObjects"); children != nil {
		if strings.TrimSpace(children.text) != "" {
			warnings = append(warnings, "unsupported Operation ChildObjects text")
		}
		for _, child := range children.children {
			warnings = append(warnings, "unsupported Operation child node: "+child.name)
		}
	}
	return MetadataOperation{Name: fields["Name"], Procedure: fields["ProcedureName"]}, warnings
}
