package dump

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

// EventSubscriptionSelection identifies an object declared in the XML dump.
type EventSubscriptionSelection struct {
	Name       string `json:"name"`
	ObjectType string `json:"object_type,omitempty"`
}

type EventSubscriptionMatch struct {
	Kind string   `json:"kind"`
	Path []string `json:"path"`
}

type EventSubscription struct {
	Name         string                   `json:"name"`
	Event        string                   `json:"event"`
	Handler      string                   `json:"handler"`
	CommonModule string                   `json:"common_module,omitempty"`
	Procedure    string                   `json:"procedure,omitempty"`
	Source       MetadataSource           `json:"source"`
	Matches      []EventSubscriptionMatch `json:"matches"`
}

type EventSubscriptionWarning struct {
	Name    string `json:"name"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

type EventSubscriptions struct {
	Selection     EventSubscriptionSelection `json:"selection"`
	Sources       []MetadataSource           `json:"sources"`
	Complete      bool                       `json:"complete"`
	Warnings      []EventSubscriptionWarning `json:"warnings,omitempty"`
	Count         int                        `json:"count"`
	Subscriptions []EventSubscription        `json:"subscriptions"`
	// Edges preserve alternate paths through shared types without repeating subgraphs.
	DefinedTypeSources map[string][]string `json:"defined_type_sources,omitempty"`
}

// eventSourceKind returns the type a subscription names to select objects of the
// kind, or "" for an unsupported kind. A constant is written through its value
// manager. The kinds listed last raise events only in the manager.
func eventSourceKind(kind string) string {
	switch kind {
	case "Document", "Catalog", "ExchangePlan", "ChartOfAccounts", "ChartOfCharacteristicTypes", "ChartOfCalculationTypes", "BusinessProcess", "Task":
		return kind + "Object"
	case "InformationRegister", "AccumulationRegister", "AccountingRegister", "CalculationRegister", "Recalculation", "Sequence":
		return kind + "RecordSet"
	case "Constant":
		return kind + "ValueManager"
	case "Report", "DataProcessor", "DocumentJournal", "Enum", "FilterCriterion", "SettingsStorage":
		return kind + "Manager"
	}
	return ""
}

// eventSourceName reports whether name can identify an object of the kind. Only a
// recalculation is nested, and its types carry the calculation register as well.
func eventSourceName(kind, name string) bool {
	if kind == "Recalculation" {
		register, recalculation, _ := strings.Cut(name, ".")
		return summaryIdentifier(NFC(register)) && summaryIdentifier(NFC(recalculation))
	}
	return summaryIdentifier(NFC(name))
}

// ReadEventSubscriptions finds subscriptions in the selected XML root without opening a code index or a live connection.
func ReadEventSubscriptions(ctx context.Context, dir string, sel EventSubscriptionSelection) (EventSubscriptions, error) {
	sel, recalculation, err := prepareEventSubscriptionSelection(ctx, sel)
	if err != nil {
		return EventSubscriptions{}, err
	}
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
		return EventSubscriptions{}, errors.New("укажите каталог XML-выгрузки через --dump или --project-root")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return EventSubscriptions{}, errMetadataSource
	}
	defer root.Close()
	prefix, err := summarySourcePrefix(root)
	if err != nil {
		return EventSubscriptions{}, err
	}
	return readEventSubscriptions(ctx, root, prefix, sel, recalculation, func() []string {
		return unaccountedExtensionNames(root, prefix)
	})
}

// ReadEventSubscriptionsAtRoot reads the exact configuration at the borrowed
// root and records the sources needed to revalidate the result. The caller
// retains ownership of root and must confirm the observation before delivery.
func ReadEventSubscriptionsAtRoot(ctx context.Context, root *os.Root, sel EventSubscriptionSelection, read *ReadObservation) (EventSubscriptions, error) {
	sel, recalculation, err := prepareEventSubscriptionSelection(ctx, sel)
	if err != nil {
		return EventSubscriptions{}, err
	}
	observed := withReadObservation(root, read)
	return readEventSubscriptions(ctx, observed, "", sel, recalculation, func() []string {
		return unaccountedExtensionNamesInRoot(observed)
	})
}

func prepareEventSubscriptionSelection(ctx context.Context, sel EventSubscriptionSelection) (EventSubscriptionSelection, string, error) {
	if err := ctx.Err(); err != nil {
		return sel, "", err
	}
	sel.Name = NFC(sel.Name)
	recalculation := ""
	switch strings.ToLower(NFC(sel.ObjectType)) {
	case "recalculation", "перерасчет", "перерасчёт":
		if !eventSourceName("Recalculation", sel.Name) {
			return sel, "", errors.New("для перерасчёта передайте name в виде РегистрРасчета.Перерасчет")
		}
		sel.Name, recalculation, _ = strings.Cut(sel.Name, ".")
		sel.ObjectType = "CalculationRegister"
	default:
		var err error
		sel.ObjectType, sel.Name, err = ResolveQualifiedMetadataName(sel.ObjectType, sel.Name, "name")
		if err != nil {
			return sel, "", err
		}
	}
	if !summaryIdentifier(sel.Name) {
		return sel, "", errors.New("передайте name с именем объекта метаданных из выгрузки")
	}
	if sel.ObjectType != "" {
		kind, ok := summaryKindOf(sel.ObjectType)
		if !ok || eventSourceKind(kind.element) == "" {
			return sel, "", errors.New("неподдерживаемый object_type для поиска подписок")
		}
		sel.ObjectType = kind.element
	}
	return sel, recalculation, nil
}

func readEventSubscriptions(ctx context.Context, root dumpReadRoot, prefix string, sel EventSubscriptionSelection, recalculation string, unaccountedExtensions func() []string) (EventSubscriptions, error) {
	var result EventSubscriptions
	conf, configSource, err := summaryRead(ctx, root, filepath.Join(prefix, "Configuration.xml"))
	if err != nil {
		return result, err
	}
	if conf.outsideText {
		return result, errors.New("Configuration.xml: malformed metadata XML")
	}
	conf, err = summaryObject(conf, "Configuration")
	if err != nil {
		return result, fmt.Errorf("Configuration.xml: %w", err)
	}
	children := conf.child("ChildObjects")
	if children == nil || strings.TrimSpace(children.text) != "" {
		return result, errors.New("Configuration.xml: требуется список объявлений ChildObjects")
	}
	var targetKind, targetName string
	var subscriptions []string
	subscriptionNames := map[string]bool{}
	definitions := map[string][]string{}
	for _, entry := range children.children {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		name := strings.TrimSpace(entry.text)
		if entry.name == "EventSubscription" || entry.name == "DefinedType" {
			if len(entry.children) != 0 || !summaryIdentifier(NFC(name)) {
				return result, fmt.Errorf("Configuration.xml: повреждено объявление %s", entry.name)
			}
			key := eventSourceNameKey(name)
			if entry.name == "EventSubscription" {
				if subscriptionNames[key] {
					return result, fmt.Errorf("Configuration.xml: повторное объявление EventSubscription.%s", name)
				}
				subscriptionNames[key] = true
				subscriptions = append(subscriptions, name)
			} else {
				definitions[key] = append(definitions[key], name)
			}
		}
		if (sel.ObjectType == "" || entry.name == sel.ObjectType) && SameName(name, sel.Name) {
			if len(entry.children) != 0 || targetKind != "" {
				return result, errors.New("неоднозначное объявление объекта в Configuration.xml, уточните object_type и проверьте дубликаты")
			}
			targetKind, targetName = entry.name, name
		}
	}
	if targetKind == "" {
		return result, errors.New("объект с указанными name и object_type не объявлен в Configuration.xml")
	}
	if eventSourceKind(targetKind) == "" {
		return result, errors.New("неподдерживаемый вид объекта для поиска подписок")
	}
	search := eventSourceSearch{
		root: root, prefix: filepath.Join(prefix, "."),
		directories: map[string][]os.DirEntry{}, definitions: definitions,
		active: map[string]bool{}, resolved: map[string]eventTypeResolution{}, edges: map[string][]string{},
	}
	target, targetSource, err := search.readXML(ctx, targetKind, targetName)
	if err != nil {
		return result, err
	}
	selected := target.child("Properties").value("Name")
	if recalculation != "" {
		nested := target.child("ChildObjects")
		i := -1
		if nested != nil {
			i = slices.IndexFunc(nested.children, func(entry *summaryXML) bool {
				return entry.name == "Recalculation" && SameName(strings.TrimSpace(entry.text), recalculation)
			})
		}
		if i < 0 {
			return result, fmt.Errorf("%s: перерасчёт с указанным именем не объявлен", targetSource.Path)
		}
		recalculation = "." + strings.TrimSpace(nested.children[i].text)
		targetKind = "Recalculation"
	}
	search.targetType, search.targetName = eventSourceKind(targetKind), targetName+recalculation
	result = EventSubscriptions{
		Selection:     EventSubscriptionSelection{Name: selected + recalculation, ObjectType: targetKind},
		Sources:       []MetadataSource{configSource, targetSource},
		Subscriptions: []EventSubscription{},
	}
	slices.Sort(subscriptions)
	var firstError error
	for _, name := range subscriptions {
		if err := ctx.Err(); err != nil {
			return EventSubscriptions{}, err
		}
		subscription, code, err := search.readSubscription(ctx, name)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return EventSubscriptions{}, ctxErr
			}
			if errors.Is(err, ErrDumpSourceChanged) || errors.Is(err, errMetadataLayout) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return EventSubscriptions{}, err
			}
			if firstError == nil {
				firstError = err
			}
			result.Warnings = append(result.Warnings, eventSubscriptionWarning(name, code))
			continue
		}
		if len(subscription.Matches) != 0 {
			result.Subscriptions = append(result.Subscriptions, subscription)
		}
	}
	if err := ctx.Err(); err != nil {
		return EventSubscriptions{}, err
	}
	if firstError != nil && len(result.Warnings) == len(subscriptions) {
		return EventSubscriptions{}, firstError
	}
	result.Count = len(result.Subscriptions)
	result.Complete = firstError == nil
	result.DefinedTypeSources = search.edges
	if !result.Complete {
		result.DefinedTypeSources = search.reachableEdges(result.Subscriptions)
	}
	for _, name := range unaccountedExtensions() {
		result.Warnings = append(result.Warnings, EventSubscriptionWarning{
			Name:    name,
			Code:    "extension_not_included",
			Message: UnaccountedExtensionsWarning([]string{name}),
		})
		result.Complete = false
	}
	// The same marker classifyManifest uses. An extension dump holds no base subscriptions.
	if props := conf.child("Properties"); props.value("ObjectBelonging") == "Adopted" {
		advice := "Объект объявлен только в расширении. Подписки на весь его вид проверьте в основной конфигурации отдельно. Если там есть другой объект того же вида, выполните поиск по нему."
		if target.child("Properties").value("ObjectBelonging") == "Adopted" {
			advice = "Повторите вызов на выгрузке основной конфигурации: там могут быть подписки на этот объект и на весь его вид."
			if recalculation != "" {
				// An adopted register says nothing about where its recalculation is declared.
				advice = "Если перерасчёт объявлен в основной конфигурации, повторите вызов на её выгрузке. Иначе проверьте в ней отдельно подписки на все перерасчёты."
			}
		}
		result.Warnings = append(result.Warnings, EventSubscriptionWarning{
			Name:    props.value("Name"),
			Code:    "base_not_included",
			Message: "Выбрана выгрузка расширения, подписки основной конфигурации не учтены. " + advice,
		})
		result.Complete = false
	}
	if err := ctx.Err(); err != nil {
		return EventSubscriptions{}, err
	}
	return result, nil
}

func (s *eventSourceSearch) readSubscription(ctx context.Context, name string) (EventSubscription, string, error) {
	obj, source, err := s.readXML(ctx, "EventSubscription", name)
	if err != nil {
		return EventSubscription{}, "subscription_xml", err
	}
	props := obj.child("Properties")
	tokens, err := eventTypeTokens(props.child("Source"))
	if err != nil {
		return EventSubscription{}, "source", fmt.Errorf("%s: Source: %w", source.Path, err)
	}
	event, handler := props.value("Event"), props.value("Handler")
	if !summaryIdentifier(event) || handler == "" || len(props.child("Event").children) != 0 || len(props.child("Handler").children) != 0 {
		return EventSubscription{}, "event_handler", fmt.Errorf("%s: требуются свойства Event и Handler", source.Path)
	}
	subscription := EventSubscription{Name: props.value("Name"), Source: source, Event: event, Handler: handler}
	if parts := strings.Split(handler, "."); len(parts) == 3 && parts[0] == "CommonModule" && summaryIdentifier(NFC(parts[1])) && summaryIdentifier(NFC(parts[2])) {
		subscription.CommonModule, subscription.Procedure = parts[1], parts[2]
	}
	seen := map[struct{ kind, origin string }]bool{}
	for _, token := range tokens {
		paths, err := s.resolve(ctx, token)
		if err != nil {
			code := "unsupported_source"
			if eventDefinedTypeName(token) != "" {
				code = "defined_type"
			}
			return EventSubscription{}, code, fmt.Errorf("%s: Source: %w", source.Path, err)
		}
		for terminal, path := range paths {
			if path == nil {
				continue
			}
			kind := [4]string{"direct", "type_set", "manager", "manager_type_set"}[terminal]
			origin := kind
			if path.next != nil {
				origin = path.token
			}
			key := struct{ kind, origin string }{kind, origin}
			if seen[key] {
				continue
			}
			seen[key] = true
			match := EventSubscriptionMatch{Kind: kind}
			for step := path; step != nil; step = step.next {
				match.Path = append(match.Path, step.token)
			}
			subscription.Matches = append(subscription.Matches, match)
		}
	}
	return subscription, "", nil
}

func eventSubscriptionWarning(name, code string) EventSubscriptionWarning {
	message := ""
	switch code {
	case "subscription_xml":
		message = "Проверьте наличие, доступность, единственность, имя и корректность XML подписки."
	case "source":
		message = "Проверьте описание Source и поддерживаемые Type/TypeSet."
	case "event_handler":
		message = "Проверьте свойства Event и Handler."
	case "unsupported_source":
		message = "Проверьте вид и написание типа источника Source."
	case "defined_type":
		message = "Проверьте объявление, XML и цепочку определяемого типа в Source, включая циклы."
	}
	return EventSubscriptionWarning{Name: name, Code: code, Message: message}
}

func (s *eventSourceSearch) reachableEdges(subscriptions []EventSubscription) map[string][]string {
	edges := map[string][]string{}
	var pending []string
	for _, sub := range subscriptions {
		for _, match := range sub.Matches {
			pending = append(pending, match.Path[0])
		}
	}
	for len(pending) > 0 {
		key := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if _, visited := edges[key]; visited {
			continue
		}
		if next, ok := s.edges[key]; ok {
			edges[key] = next
			pending = append(pending, next...)
		}
	}
	return edges
}

func (s *eventSourceSearch) readXML(ctx context.Context, kind, name string) (*summaryXML, MetadataSource, error) {
	layout, _ := summaryKindOf(kind)
	object, source, err := readSummarySelectedObjectWithListing(ctx, s.root, s.prefix, layout.folder, kind, name, s.readDir)
	if err != nil {
		return nil, source, fmt.Errorf("%s.%s: %w", kind, name, err)
	}
	if object.outsideText || len(object.child("Properties").child("Name").children) != 0 {
		return nil, source, fmt.Errorf("%s: malformed metadata XML", source.Path)
	}
	return object, source, nil
}

func eventTypeTokens(node *summaryXML) ([]string, error) {
	if node != nil {
		tokens, unsupported := summaryList(node, "Type", "TypeSet", "NumberQualifiers", "StringQualifiers", "DateQualifiers")
		if !unsupported && (len(tokens) != 0 || len(node.children) == 0) {
			return tokens, nil
		}
	}
	return nil, errors.New("отсутствует или не поддерживается описание типов в XML")
}

type eventSourcePath struct {
	token string
	next  *eventSourcePath
}

// A source can reach the same object by its exact type and by the set for its kind,
// for the object or record set and for its manager.
type eventSourcePaths [4]*eventSourcePath

type eventTypeResolution struct {
	paths eventSourcePaths
	err   error
}

type eventSourceSearch struct {
	root                           dumpReadRoot
	prefix, targetType, targetName string
	directories                    map[string][]os.DirEntry
	definitions                    map[string][]string
	active                         map[string]bool
	resolved                       map[string]eventTypeResolution
	edges                          map[string][]string
}

func (s *eventSourceSearch) readDir(dir string) ([]os.DirEntry, error) {
	if entries, found := s.directories[dir]; found {
		return entries, nil
	}
	entries, err := readDirInRoot(s.root, dir)
	if err == nil && (dir == s.prefix || filepath.Dir(dir) == s.prefix) {
		s.directories[dir] = entries
	}
	return entries, err
}

func eventDefinedTypeName(token string) string {
	name, ok := strings.CutPrefix(token, "cfg:DefinedType.")
	if ok && summaryIdentifier(NFC(name)) {
		return name
	}
	return ""
}

func (s *eventSourceSearch) resolve(ctx context.Context, token string) (eventSourcePaths, error) {
	var paths eventSourcePaths
	if err := ctx.Err(); err != nil {
		return paths, err
	}
	switch token {
	case "xs:string", "xs:decimal", "xs:boolean", "xs:dateTime", "xs:double", "xs:float", "xs:integer", "xs:base64Binary", "v8:ValueStorage", "v8:UUID", "v8:TypeDescription":
		return paths, nil
	}
	if name := eventDefinedTypeName(token); name != "" {
		return s.resolveDefinedType(ctx, name)
	}
	if typ, ok := strings.CutPrefix(token, "cfg:"); ok {
		kind, name, named := strings.Cut(typ, ".")
		for _, suffix := range []string{"Object", "RecordSet", "ValueManager", "Ref", "Manager"} {
			base, ok := strings.CutSuffix(kind, suffix)
			if !ok {
				continue
			}
			sourceKind := eventSourceKind(base)
			if sourceKind != "" && (sourceKind == kind || suffix == "Manager") && (!named || eventSourceName(base, name)) {
				if sourceKind == s.targetType {
					terminal := 0
					if suffix == "Manager" {
						terminal = 2
					}
					if !named {
						paths[terminal+1] = &eventSourcePath{token: token}
					} else if SameName(name, s.targetName) {
						paths[terminal] = &eventSourcePath{token: token}
					}
				}
				return paths, nil
			}
			if suffix == "Ref" || suffix == "Manager" {
				_, knownKind := objectTypeToDumpDir[base]
				if (knownKind || base == "InformationRegisterRecord" || base == "Sequence") && (!named || summaryIdentifier(NFC(name))) {
					return paths, nil
				}
			}
		}
		switch kind {
		case "RecalculationRecord":
			if !named || eventSourceName("Recalculation", name) {
				return paths, nil
			}
		}
	}
	return paths, errors.New("неподдерживаемый тип источника подписки")
}

func (s *eventSourceSearch) resolveDefinedType(ctx context.Context, name string) (paths eventSourcePaths, err error) {
	declarations := s.definitions[eventSourceNameKey(name)]
	if len(declarations) == 0 {
		return paths, fmt.Errorf("DefinedType.%s не объявлен в Configuration.xml", name)
	}
	if len(declarations) > 1 {
		return paths, fmt.Errorf("неоднозначное объявление DefinedType.%s", name)
	}
	declared := declarations[0]
	if found, ok := s.resolved[declared]; ok {
		return found.paths, found.err
	}
	if s.active[declared] {
		return paths, fmt.Errorf("цикл определяемых типов в DefinedType.%s", declared)
	}
	s.active[declared] = true
	defer func() {
		delete(s.active, declared)
		s.resolved[declared] = eventTypeResolution{paths: paths, err: err}
	}()
	obj, source, err := s.readXML(ctx, "DefinedType", declared)
	if err != nil {
		return paths, err
	}
	tokens, err := eventTypeTokens(obj.child("Properties").child("Type"))
	if err != nil {
		return paths, fmt.Errorf("%s: Type: %w", source.Path, err)
	}
	key := "cfg:DefinedType." + declared
	for _, token := range tokens {
		next, err := s.resolve(ctx, token)
		if err != nil {
			return paths, fmt.Errorf("%s: Type: %w", source.Path, err)
		}
		for terminal, path := range next {
			if path != nil {
				if !slices.Contains(s.edges[key], path.token) {
					s.edges[key] = append(s.edges[key], path.token)
				}
				if paths[terminal] == nil {
					paths[terminal] = &eventSourcePath{token: key, next: path}
				}
			}
		}
	}
	return paths, nil
}

// Like SameName, compare NFC names using Unicode simple folding.
func eventSourceNameKey(name string) string {
	return strings.Map(func(r rune) rune {
		smallest := r
		for next := unicode.SimpleFold(r); next != r; next = unicode.SimpleFold(next) {
			smallest = min(smallest, next)
		}
		return smallest
	}, NFC(name))
}
