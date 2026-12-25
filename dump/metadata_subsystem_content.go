package dump

import "fmt"

func validateSubsystemContentSelection(sel MetadataSelection) error {
	if sel.SubsystemContentOffset == nil && sel.SubsystemContentLimit == nil {
		return nil
	}
	kind, known := summaryKindOf(sel.ObjectType)
	if sel.Kind != "subsystem" && !(sel.Kind == "object" && known && kind.element == "Subsystem") {
		return fmt.Errorf("subsystem_content_offset and subsystem_content_limit require a subsystem")
	}
	if sel.SubsystemContentOffset != nil && (*sel.SubsystemContentOffset < 0 || *sel.SubsystemContentOffset > 2147483647) {
		return fmt.Errorf("subsystem_content_offset must be an integer from 0 to 2147483647")
	}
	if sel.SubsystemContentLimit != nil && (*sel.SubsystemContentLimit < 1 || *sel.SubsystemContentLimit > 500) {
		return fmt.Errorf("subsystem_content_limit must be an integer from 1 to 500")
	}
	return nil
}
