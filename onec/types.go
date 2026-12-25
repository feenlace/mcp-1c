package onec

// ObjectStructure represents the structure of a 1C metadata object.
type ObjectStructure struct {
	Name               string          `json:"name"`
	Synonym            string          `json:"synonym"`
	Attributes         []Attribute     `json:"attributes"`
	StandardAttributes []Attribute     `json:"standardAttributes,omitempty"`
	TabularParts       []TabularPart   `json:"tabularParts,omitempty"`
	Dimensions         []Attribute     `json:"dimensions,omitempty"`
	Resources          []Attribute     `json:"resources,omitempty"`
	Values             []EnumValue     `json:"values,omitempty"`
	Types              []string        `json:"types,omitempty"`      // состав ОпределяемогоТипа (DefinedType)
	Content            []string        `json:"content,omitempty"`    // Состав подсистемы (Subsystem): полные имена объектов
	Subsystems         []SubsystemNode `json:"subsystems,omitempty"` // вложенные подсистемы (Subsystem)
	// Ambiguous carries the full metadata names of every subsystem matching an
	// ambiguous short Subsystem name (get_object_structure). When set, the server
	// could not resolve a single subsystem and the caller must retry with a full
	// name; the other fields are unset. Mirrors the all-matches contract used by
	// analyze_subsystems action=containing.
	Ambiguous []string `json:"ambiguous,omitempty"`
	// Warnings carries non-fatal diagnostics from the 1C subsystem tree builder
	// (get_object_structure, object_type=Subsystem): a subsystem whose Состав, full
	// name or child recursion threw while being collected is truncated, and its
	// name plus the error text are recorded here so a degraded (partial) membership
	// view is visible to the caller instead of being silently trusted as complete.
	// Mirrors SubsystemForest.Warnings.
	Warnings []string `json:"warnings,omitempty"`
	// DCS is present after a complete read of a report's main schema.
	DCS *DCSInfo `json:"dcs,omitempty"`
	// DCSStatus distinguishes an absent schema from a read failure. An empty
	// status with nil DCS carries no assertion, as on old HTTP and EPF.
	DCSStatus string `json:"dcsStatus,omitempty"`
}

// DCSInfo contains the datasets and parameters of the main schema.
type DCSInfo struct {
	DataSets   []DCSDataSet   `json:"dataSets"`
	Parameters []DCSParameter `json:"parameters,omitempty"`
}

// DCSDataSet describes a dataset, including the children of a union.
type DCSDataSet struct {
	Name     string       `json:"name"`
	Kind     string       `json:"kind"`
	Query    string       `json:"query,omitempty"`
	Children []DCSDataSet `json:"children,omitempty"`
}

// DCSParameter contains a schema parameter's name and title.
type DCSParameter struct {
	Name  string `json:"name"`
	Title string `json:"title,omitempty"`
}

// SubsystemNode represents one subsystem in a subsystem tree: its member
// composition (Content, full metadata names) and any nested child subsystems.
type SubsystemNode struct {
	Name       string          `json:"name"`
	FullName   string          `json:"fullName"`
	Synonym    string          `json:"synonym"`
	Content    []string        `json:"content"`
	Subsystems []SubsystemNode `json:"subsystems,omitempty"`
}

// SubsystemForest is the response from the /subsystems endpoint: the full tree
// of root subsystems plus the flat list of all applied objects' full names.
// It feeds the analyze_subsystems tool (orphans / containing / intersections).
type SubsystemForest struct {
	Subsystems []SubsystemNode `json:"subsystems"`
	AllObjects []string        `json:"allObjects"`
	// Warnings carries non-fatal diagnostics from the 1C universe builder: an
	// applied collection that threw while being enumerated is skipped, and its
	// name plus the error text are recorded here so a degraded (partial) universe
	// is visible to the caller instead of being silently trusted as complete.
	Warnings []string `json:"warnings,omitempty"`
}

// Attribute represents a metadata object attribute.
type Attribute struct {
	Name    string `json:"name"`
	Synonym string `json:"synonym"`
	Type    string `json:"type"`
}

// TabularPart represents a tabular part of a metadata object.
type TabularPart struct {
	Name               string      `json:"name"`
	Attributes         []Attribute `json:"attributes"`
	StandardAttributes []Attribute `json:"standardAttributes,omitempty"`
}

// EnumValue represents a single value of a 1C Enum metadata object.
type EnumValue struct {
	Name    string `json:"name"`
	Synonym string `json:"synonym"`
	Comment string `json:"comment"`
}

// QueryRequest is the request body for the query endpoint.
type QueryRequest struct {
	Query      string         `json:"query"`
	Limit      int            `json:"limit"`
	Parameters map[string]any `json:"parameters,omitempty"`
}

// QueryResult is the response from the query endpoint.
type QueryResult struct {
	Columns   []string `json:"columns"`
	Rows      [][]any  `json:"rows"`
	Total     int      `json:"total"`
	Truncated bool     `json:"truncated"`
}

// VersionInfo represents the extension version response.
type VersionInfo struct {
	Version string `json:"version"`
}

// FormStructure represents the structure of a 1C form.
type FormStructure struct {
	Name     string        `json:"name"`
	Title    string        `json:"title"`
	Elements []FormElement `json:"elements"`
	Commands []FormCommand `json:"commands,omitempty"`
	Handlers []FormHandler `json:"handlers,omitempty"`
	Warnings []string      `json:"warnings,omitempty"`
}

// FormElement represents an element on a 1C form.
type FormElement struct {
	Name        string        `json:"name"`
	Type        string        `json:"type"`
	Title       string        `json:"title,omitempty"`
	DataPath    string        `json:"dataPath,omitempty"`
	CommandName string        `json:"-"`
	ParentName  string        `json:"-"`
	Events      []FormHandler `json:"events,omitempty"`
}

// FormCommand represents a form command.
type FormCommand struct {
	Name     string `json:"name"`
	Action   string `json:"action"`
	CallType string `json:"callType,omitempty"`
}

// FormHandler represents an event handler on a form.
type FormHandler struct {
	Event    string `json:"event"`
	Handler  string `json:"handler"`
	CallType string `json:"-"`
}

// ValidateQueryRequest is the request body for the validate-query endpoint.
type ValidateQueryRequest struct {
	Query string `json:"query"`
}

// ValidateQueryResult is the response from the validate-query endpoint.
type ValidateQueryResult struct {
	Valid  bool     `json:"valid"`
	Errors []string `json:"errors,omitempty"`
}

// EventLogRequest is the request body for the eventlog endpoint.
type EventLogRequest struct {
	StartDate string `json:"start_date,omitempty"`
	EndDate   string `json:"end_date,omitempty"`
	Level     string `json:"level,omitempty"`
	// Event names the record must carry one of. A LIST rather than one name,
	// because the platform's own filter key takes a list and an incident is
	// normally read across several events at once.
	//
	// omitempty is load-bearing.
	Event []string `json:"event,omitempty"`
	User  string   `json:"user,omitempty"`
	Limit int      `json:"limit,omitempty"`
}

// EventLogResult is the response from the eventlog endpoint.
type EventLogResult struct {
	Events []EventLogEntry `json:"events"`
	Total  int             `json:"total"`
}

// ConfigurationInfo represents general information about the 1C infobase and configuration.
type ConfigurationInfo struct {
	Name            string `json:"name"`
	Version         string `json:"version"`
	Vendor          string `json:"vendor"`
	PlatformVersion string `json:"platform_version"`
	Mode            string `json:"mode"`
}

// EventLogEntry represents a single event log record.
type EventLogEntry struct {
	Date  string `json:"date"`
	Level string `json:"level"`
	Event string `json:"event"`
	// EventPresentation is the phrase the 1С event log window prints for Event,
	// which is the only name most readers have: Event itself is a technical
	// identifier and is the only thing the filter accepts.
	EventPresentation string `json:"event_presentation,omitempty"`
	User              string `json:"user"`
	Computer          string `json:"computer,omitempty"`
	Metadata          string `json:"metadata,omitempty"`
	Data              string `json:"data,omitempty"`
	Comment           string `json:"comment,omitempty"`
	Transaction       string `json:"transaction,omitempty"`
}

// StorageStructure is the answer of GET /storage/{type}/{name}: the DBMS tables
// the platform keeps one metadata object in, as ПолучитьСтруктуруХраненияБазыДанных
// reports them with database names (ИменаБазыДанных = Истина).
type StorageStructure struct {
	Name     string         `json:"name"`
	FullName string         `json:"full_name"`
	Tables   []StorageTable `json:"tables"`
}

// StorageTable is one DBMS table of a metadata object.
type StorageTable struct {
	StorageName string         `json:"storage_name"` // имя таблицы в СУБД, например _Reference441
	TableName   string         `json:"table_name"`   // имя таблицы в языке запросов, например Справочник.Номенклатура
	Metadata    string         `json:"metadata"`     // полное имя объекта метаданных, которому таблица принадлежит
	Purpose     string         `json:"purpose"`      // назначение: Основная, ТабличнаяЧасть, Итоги и т.д.
	Fields      []StorageField `json:"fields"`
	Indexes     []StorageIndex `json:"indexes"`
}

// StorageField is one column of a storage table, or one column of an index.
type StorageField struct {
	Name        string `json:"name"`         // имя поля в языке запросов
	StorageName string `json:"storage_name"` // имя колонки в СУБД
	Metadata    string `json:"metadata"`     // полное имя реквизита, пустое у служебных колонок
}

// StorageIndex is one DBMS index of a storage table.
type StorageIndex struct {
	Name        string         `json:"name"`
	StorageName string         `json:"storage_name"`
	Fields      []StorageField `json:"fields"`
}
