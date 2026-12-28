"""Эталонная конфигурация 1С: одна модель, из которой собираются XML-выгрузка и ответы поддельной базы.

Всё, что проверяет сканер, известно заранее из этого файла. Имена вымышленные.
"""

from __future__ import annotations

import hashlib
from typing import Any, NamedTuple


class Kind(NamedTuple):
    en: str      # тег XML и вид на английском
    folder: str  # каталог выгрузки
    ru: str      # вид на русском, как в полном имени
    many: str    # коллекция метаданных


KINDS = {k.en: k for k in (Kind(*x) for x in [
    ("Catalog", "Catalogs", "Справочник", "Справочники"), ("Document", "Documents", "Документ", "Документы"),
    ("Enum", "Enums", "Перечисление", "Перечисления"), ("Report", "Reports", "Отчет", "Отчеты"),
    ("DataProcessor", "DataProcessors", "Обработка", "Обработки"),
    ("InformationRegister", "InformationRegisters", "РегистрСведений", "РегистрыСведений"),
    ("AccumulationRegister", "AccumulationRegisters", "РегистрНакопления", "РегистрыНакопления"),
    ("AccountingRegister", "AccountingRegisters", "РегистрБухгалтерии", "РегистрыБухгалтерии"),
    ("CalculationRegister", "CalculationRegisters", "РегистрРасчета", "РегистрыРасчета"),
    ("ChartOfAccounts", "ChartsOfAccounts", "ПланСчетов", "ПланыСчетов"),
    ("ChartOfCharacteristicTypes", "ChartsOfCharacteristicTypes", "ПланВидовХарактеристик", "ПланыВидовХарактеристик"),
    ("ChartOfCalculationTypes", "ChartsOfCalculationTypes", "ПланВидовРасчета", "ПланыВидовРасчета"),
    ("ExchangePlan", "ExchangePlans", "ПланОбмена", "ПланыОбмена"),
    ("BusinessProcess", "BusinessProcesses", "БизнесПроцесс", "БизнесПроцессы"), ("Task", "Tasks", "Задача", "Задачи"),
    ("Constant", "Constants", "Константа", "Константы"), ("CommonModule", "CommonModules", "ОбщийМодуль", "ОбщиеМодули"),
    ("CommonForm", "CommonForms", "ОбщаяФорма", "ОбщиеФормы"), ("CommonCommand", "CommonCommands", "ОбщаяКоманда", "ОбщиеКоманды"),
    ("CommandGroup", "CommandGroups", "ГруппаКоманд", "ГруппыКоманд"), ("CommonTemplate", "CommonTemplates", "ОбщийМакет", "ОбщиеМакеты"),
    ("CommonPicture", "CommonPictures", "ОбщаяКартинка", "ОбщиеКартинки"), ("DefinedType", "DefinedTypes", "ОпределяемыйТип", "ОпределяемыеТипы"),
    ("HTTPService", "HTTPServices", "HTTPСервис", "HTTPСервисы"), ("WebService", "WebServices", "WebСервис", "WebСервисы"),
    ("XDTOPackage", "XDTOPackages", "ПакетXDTO", "ПакетыXDTO"), ("SessionParameter", "SessionParameters", "ПараметрСеанса", "ПараметрыСеанса"),
    ("ScheduledJob", "ScheduledJobs", "РегламентноеЗадание", "РегламентныеЗадания"), ("Role", "Roles", "Роль", "Роли"),
    ("FunctionalOption", "FunctionalOptions", "ФункциональнаяОпция", "ФункциональныеОпции"),
    ("FunctionalOptionsParameter", "FunctionalOptionsParameters", "ПараметрФункциональныхОпций", "ПараметрыФункциональныхОпций"),
    ("EventSubscription", "EventSubscriptions", "ПодпискаНаСобытие", "ПодпискиНаСобытия"),
    ("DocumentJournal", "DocumentJournals", "ЖурналДокументов", "ЖурналыДокументов"),
    ("SettingsStorage", "SettingsStorages", "ХранилищеНастроек", "ХранилищаНастроек"),
    ("Style", "Styles", "Стиль", "Стили"), ("StyleItem", "StyleItems", "ЭлементСтиля", "ЭлементыСтиля"),
    ("FilterCriterion", "FilterCriteria", "КритерийОтбора", "КритерииОтбора"), ("Sequence", "Sequences", "Последовательность", "Последовательности"),
    ("CommonAttribute", "CommonAttributes", "ОбщийРеквизит", "ОбщиеРеквизиты"),
    ("DocumentNumerator", "DocumentNumerators", "НумераторДокументов", "НумераторыДокументов"),
    ("WSReference", "WSReferences", "WSСсылка", "WSСсылки"), ("ExternalDataSource", "ExternalDataSources", "ВнешнийИсточникДанных", "ВнешниеИсточникиДанных"),
    ("Bot", "Bots", "Бот", "Боты"), ("IntegrationService", "IntegrationServices", "СервисИнтеграции", "СервисыИнтеграции"),
    ("Subsystem", "Subsystems", "Подсистема", "Подсистемы"), ("Language", "Languages", "Язык", "Языки"),
])}

NS = ('xmlns="http://v8.1c.ru/8.3/MDClasses" xmlns:app="http://v8.1c.ru/8.2/managed-application/core" '
      'xmlns:cfg="http://v8.1c.ru/8.1/data/enterprise/current-config" xmlns:v8="http://v8.1c.ru/8.1/data/core" '
      'xmlns:v8ui="http://v8.1c.ru/8.1/data/ui" xmlns:xr="http://v8.1c.ru/8.3/xcf/readable" '
      'xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" version="2.17"')
HEAD = '<?xml version="1.0" encoding="UTF-8"?>\n'


def uuid(seed: str) -> str:
    h = hashlib.md5(seed.encode("utf-8")).hexdigest()
    return f"{h[:8]}-{h[8:12]}-{h[12:16]}-{h[16:20]}-{h[20:]}"


def loc(tag: str, text: str, en: str = "") -> str:
    if not text:
        return f"<{tag}/>"
    more = f"<v8:item><v8:lang>en</v8:lang><v8:content>{en}</v8:content></v8:item>" if en else ""
    return f"<{tag}><v8:item><v8:lang>ru</v8:lang><v8:content>{text}</v8:content></v8:item>{more}</{tag}>"


STR = "xs:string"
NUM = "xs:decimal"
QUAL = {STR: "<v8:StringQualifiers><v8:Length>50</v8:Length><v8:AllowedLength>Variable</v8:AllowedLength></v8:StringQualifiers>",
        NUM: "<v8:NumberQualifiers><v8:Digits>15</v8:Digits><v8:FractionDigits>2</v8:FractionDigits><v8:AllowedSign>Any</v8:AllowedSign></v8:NumberQualifiers>",
        "xs:dateTime": "<v8:DateQualifiers><v8:DateFractions>DateTime</v8:DateFractions></v8:DateQualifiers>"}


def typ(types: str | list[str], tag: str = "Type") -> str:
    types = [types] if isinstance(types, str) else types
    body = "".join(f"<v8:TypeSet>{t[1:]}</v8:TypeSet>" if t.startswith("*") else f"<v8:Type>{t}</v8:Type>" for t in types)
    return f"<{tag}>{body}{''.join(QUAL.get(t, '') for t in types)}</{tag}>"


def child(tag: str, name: str, seed: str, props: str = "", kids: str = "", syn: str = "") -> str:
    return (f'<{tag} uuid="{uuid(seed + tag + name)}"><Properties><Name>{name}</Name>{loc("Synonym", syn or name)}<Comment/>{props}</Properties>'
            + (f"<ChildObjects>{kids}</ChildObjects>" if kids else "") + f"</{tag}>")


def items(tag: str, values: list[str], item: str = "xr:Item") -> str:
    return f"<{tag}>" + "".join(f'<{item} xsi:type="xr:MDObjectRef">{v}</{item}>' for v in values) + f"</{tag}>" if values else f"<{tag}/>"


class Obj:
    """Объект конфигурации. Поля повторяют то, что показывает get_object_structure."""

    def __init__(self, kind: str, name: str, syn: str = "", **kw: Any):
        self.kind, self.name, self.syn = kind, name, syn or name
        self.attrs: list[tuple] = kw.get("attrs", [])       # (имя, синоним, типы)
        self.dims: list[tuple] = kw.get("dims", [])
        self.res: list[tuple] = kw.get("res", [])
        self.tabs: list[tuple] = kw.get("tabs", [])         # (имя, [реквизиты])
        self.values: list[tuple] = kw.get("values", [])     # (имя, синоним)
        self.types: list[str] = kw.get("types", [])
        self.forms: dict[str, str] = kw.get("forms", {})    # имя → Form.xml
        self.templates: list[str] = kw.get("templates", [])
        self.commands: list[str] = kw.get("commands", [])
        self.modules: dict[str, str] = kw.get("modules", {})  # путь внутри каталога объекта → текст
        self.props: str = kw.get("props", "")
        self.kids: str = kw.get("kids", "")                 # дочерние узлы особых видов
        self.extra: dict[str, str] = kw.get("extra", {})    # прочие файлы объекта

    @property
    def ru(self) -> str:
        return f"{KINDS[self.kind].ru}.{self.name}"

    @property
    def path(self) -> str:
        return f"{KINDS[self.kind].folder}/{self.name}"


# ─────────────────────────────── тексты модулей ─────────────────────────────

M_ORDERS = '''// Рассчитывает сумму строки заказа покупателя.
Функция РассчитатьСумму(Цена, Количество) Экспорт
	Сумма = Цена * Количество;
	Возврат ОбщегоНазначения.ОкруглитьСумму(Сумма);
КонецФункции

Процедура ОбработатьЗаказ(Заказ, Отказ = Ложь) Экспорт
	Если Не ЗначениеЗаполнено(Заказ) Тогда
		ВызватьИсключение "Заказ не заполнен";
	КонецЕсли;
	Для Каждого Строка Из Заказ.Товары Цикл
		Строка.Сумма = РассчитатьСумму(Строка.Цена, Строка.Количество);
	КонецЦикла;
	Запрос = Новый Запрос;
	Запрос.Текст =
	"ВЫБРАТЬ
	|	Номенклатура.Ссылка КАК Ссылка
	|ИЗ
	|	Справочник.Номенклатура КАК Номенклатура
	|ГДЕ
	|	Номенклатура.Наименование = &МаркерТекстаЗапроса";
	Результат = Запрос.Выполнить();
КонецПроцедуры

Процедура ПередЗаписьюЗаказа(Источник, Отказ, РежимЗаписи, РежимПроведения) Экспорт
	ОбработатьЗаказ(Источник, Отказ);
КонецПроцедуры
'''

M_COMMON = '''// Округляет сумму до копеек.
Функция ОкруглитьСумму(Значение) Экспорт
	Возврат Окр(Значение, 2);
КонецФункции

Процедура ПриЗаписиСправочника(Источник, Отказ) Экспорт
	Позиция = СтрНайти(Источник.Наименование, "маркер");
КонецПроцедуры
'''

# Особые случаи разбора модулей: русские и английские слова, препроцессор, строки, комментарии, CRLF, BOM.
M_TRICKY = '''#Область Публичные

&НаСервере
Асинх Функция ВыбратьПоУмолчанию(Знач Параметр = "Процедура", Имя = Неопределено) Экспорт
	// Процедура ЛожнаяВКомментарии()
	Текст = "Процедура ЛожнаяВСтроке()
	|КонецПроцедуры
	|// это текст строки, а не комментарий";
	Ждать Подождать(Параметр);
	Возврат Текст;
КонецФункции

#Если Сервер Тогда

Procedure EnglishName(Param) Export
	Message("marker_english");
	If Param Then
		Return;
	EndIf;
EndProcedure

#КонецЕсли

Процедура БезПробелов(А,Б)Экспорт ПризнакОдин=А;ПризнакДва=Б;КонецПроцедуры

Процедура РазныеСтроки(А)
	ПризнакОдин = А;
#Если Клиент Тогда
	ПризнакТри = 1;
#Иначе
	ПризнакДва = 2;
#КонецЕсли
КонецПроцедуры

#КонецОбласти
'''


def marker(path: str) -> str:
    """Уникальное слово модуля: по нему видно, что модуль попал в индекс под своим именем."""
    return "Маркер" + uuid(path)[:8]


def plain(path: str, body: str = "") -> str:
    return f"// Модуль {path}\nПроцедура {marker(path)}() Экспорт\n\tСообщить(\"{path}\");\n{body}КонецПроцедуры\n"


# ─────────────────────────────── формы ───────────────────────────────────────

FORM_NS = ('xmlns="http://v8.1c.ru/8.3/xcf/logform" xmlns:v8="http://v8.1c.ru/8.1/data/core" xmlns:cfg="http://v8.1c.ru/8.1/data/enterprise/current-config" '
           'xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xmlns:app="http://v8.1c.ru/8.2/managed-application/core" version="2.17"')


def form(title: str = "", body: str = "", events: str = "", attributes: str = "", commands: str = "") -> str:
    return (HEAD + f"<Form {FORM_NS}>\n{loc('Title', title) if title else ''}"
            f"<AutoTitle>false</AutoTitle><AutoCommandBar name=\"ФормаКоманднаяПанель\" id=\"-1\"/>"
            f"{'<Events>' + events + '</Events>' if events else ''}<ChildItems>{body}</ChildItems>"
            f"<Attributes>{attributes}</Attributes>{'<Commands>' + commands + '</Commands>' if commands else ''}\n</Form>\n")


FORM_DOC = form(
    "Заказ покупателя (форма)",
    '<UsualGroup name="ГруппаШапка" id="1"><Title><v8:item><v8:lang>ru</v8:lang><v8:content>Шапка</v8:content></v8:item></Title><ExtendedTooltip name="ГруппаШапкаПодсказка" id="2"/>'
    '<ChildItems><InputField name="Контрагент" id="3"><DataPath>Объект.Контрагент</DataPath><Title><v8:item><v8:lang>ru</v8:lang><v8:content>Покупатель | клиент</v8:content></v8:item></Title>'
    '<ContextMenu name="КонтрагентКонтекстноеМеню" id="4"/><Events><Event name="OnChange">КонтрагентПриИзменении</Event><Event name="StartChoice">КонтрагентНачалоВыбора</Event></Events></InputField>'
    '<CheckBoxField name="Срочный" id="5"><DataPath>Объект.Срочный</DataPath></CheckBoxField></ChildItems></UsualGroup>'
    '<Pages name="Страницы" id="6"><ChildItems><Page name="СтраницаТовары" id="7"><ChildItems><Table name="Товары" id="8"><DataPath>Объект.Товары</DataPath>'
    '<Events><Event name="OnEditEnd">ТоварыПриОкончанииРедактирования</Event></Events>'
    '<ChildItems><InputField name="ТоварыНоменклатура" id="9"><DataPath>Объект.Товары.Номенклатура</DataPath></InputField></ChildItems></Table></ChildItems></Page></ChildItems></Pages>'
    '<Button name="Заполнить" id="10"><Type>UsualButton</Type><CommandName>Form.Command.Заполнить</CommandName></Button>'
    '<LabelDecoration name="Надпись" id="11"><Title formatted="false"><v8:item><v8:lang>ru</v8:lang><v8:content>Просто надпись</v8:content></v8:item></Title></LabelDecoration>',
    '<Event name="OnCreateAtServer">ПриСозданииНаСервере</Event><Event name="OnOpen">ПриОткрытии</Event>',
    '<Attribute name="Объект" id="1"><Type><v8:Type>cfg:DocumentObject.ЗаказПокупателя</v8:Type></Type><MainAttribute>true</MainAttribute></Attribute>'
    '<Attribute name="Подбор" id="2"><Title><v8:item><v8:lang>ru</v8:lang><v8:content>Подбор товаров</v8:content></v8:item></Title><Type><v8:Type>v8:ValueTable</v8:Type></Type>'
    '<Columns><Column name="Остаток" id="1"><Type><v8:Type>xs:decimal</v8:Type></Type></Column></Columns></Attribute>',
    '<Command name="Заполнить" id="1"><Title><v8:item><v8:lang>ru</v8:lang><v8:content>Заполнить</v8:content></v8:item></Title><Action>ЗаполнитьТовары</Action></Command>')

FORM_LIST = form(
    "Заказы", '<Table name="Список" id="1"><DataPath>Список</DataPath><ChildItems><LabelField name="Номер" id="2"><DataPath>Список.Number</DataPath></LabelField></ChildItems></Table>',
    '<Event name="OnOpen">ПриОткрытии</Event>',
    '<Attribute name="Список" id="1"><Type><v8:Type>cfg:DynamicList</v8:Type></Type><MainAttribute>true</MainAttribute>'
    '<Settings xsi:type="DynamicList"><ManualQuery>true</ManualQuery><QueryText>ВЫБРАТЬ Документ.Номер ИЗ Документ.ЗаказПокупателя КАК Документ</QueryText><MainTable>Document.ЗаказПокупателя</MainTable></Settings></Attribute>')

M_FORM = '''&НаКлиенте
Процедура ПриОткрытии(Отказ)
	ЗаполнитьТовары(Неопределено);
КонецПроцедуры

&НаКлиенте
Процедура ЗаполнитьТовары(Команда)
	СообщитьМаркерФормы();
КонецПроцедуры

&НаСервере
Процедура СообщитьМаркерФормы()
КонецПроцедуры
'''


def simple_form(name: str) -> str:
    return form("Форма " + name, f'<InputField name="Поле{name}" id="1"><DataPath>Объект.Код</DataPath></InputField>', "<Event name=\"OnOpen\">ПриОткрытии</Event>",
                '<Attribute name="Объект" id="1"><Type><v8:Type>xs:string</v8:Type></Type><MainAttribute>true</MainAttribute></Attribute>')


# ─────────────────────────────── объекты ─────────────────────────────────────

def ref(kind: str, name: str) -> str:
    return f"cfg:{kind}Ref.{name}"


def predefined(kind: str, rows: str) -> str:
    return HEAD + f'<PredefinedData xmlns="http://v8.1c.ru/8.3/xcf/predef" xmlns:v8="http://v8.1c.ru/8.1/data/core" xmlns:cfg="http://v8.1c.ru/8.1/data/enterprise/current-config" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:type="{kind}PredefinedItems" version="2.17">\n{rows}</PredefinedData>\n'


def pitem(name: str, code: str, folder: bool = False, kids: str = "", seed: str = "", more: str = "") -> str:
    return (f'<Item id="{uuid("predef" + seed + name)}"><Name>{name}</Name><Code>{code}</Code><Description>{name} описание</Description>{more}<IsFolder>{str(folder).lower()}</IsFolder>'
            + (f"<ChildItems>{kids}</ChildItems>" if kids else "") + "</Item>\n")


def common_module(name: str, text: str, syn: str = "") -> Obj:
    return Obj("CommonModule", name, syn, modules={"Ext/Module.bsl": text},
               props="<Global>false</Global><ClientManagedApplication>false</ClientManagedApplication><Server>true</Server><ExternalConnection>true</ExternalConnection>"
                     "<ClientOrdinaryApplication>false</ClientOrdinaryApplication><ServerCall>false</ServerCall><Privileged>false</Privileged><ReturnValuesReuse>DontUse</ReturnValuesReuse>")


def subscription(name: str, sources: list[str], event: str, handler: str) -> Obj:
    return Obj("EventSubscription", name, props=typ(sources, "Source") + f"<Event>{event}</Event><Handler>CommonModule.{handler}</Handler>")


# Состав общего реквизита Филиал: (объект, использование)
COMMON_USE = [("Catalog.Контрагенты", "Use"), ("Document.Оплата", "DontUse"), ("Catalog.Склады", "Auto")]
OBJECTS: list[Obj] = [
    Obj("Catalog", "Контрагенты", "Контрагенты", attrs=[("ИНН", "ИНН", STR), ("ОсновнойДоговор", "Основной договор", ref("Catalog", "Договоры"))],
        tabs=[("КонтактнаяИнформация", [("Вид", "Вид", STR), ("Значение", "Значение", STR)])],
        forms={"ФормаВыбора": simple_form("Выбора"), "ФормаЭлемента": simple_form("Элемента")}, templates=["Карточка"], commands=["ОткрытьДосье"],
        props="<DefaultObjectForm>Catalog.Контрагенты.Form.ФормаЭлемента</DefaultObjectForm><InputByString><xr:Field>Catalog.Контрагенты.StandardAttribute.Description</xr:Field></InputByString>",
        modules={"Ext/ObjectModule.bsl": "", "Ext/ManagerModule.bsl": "", "Commands/ОткрытьДосье/Ext/CommandModule.bsl": ""},
        extra={"Ext/Predefined.xml": predefined("Catalog", pitem("Розница", "000000001", True, pitem("РозничныйПокупатель", "000000002", seed="k")) + pitem("Служебный", "000000003"))}),
    Obj("Catalog", "Договоры", "Договоры контрагентов", attrs=[("Сумма", "Сумма договора", NUM)], props=items("Owners", ["Catalog.Контрагенты"])),
    Obj("Catalog", "Номенклатура", "Номенклатура", attrs=[("ВидЦены", "Вид цены", ref("Enum", "ВидыЦен")), ("Артикул", "Артикул", STR)], modules={"Ext/ObjectModule.bsl": ""}),
    Obj("Catalog", "Склады", "Склады", attrs=[]),
    Obj("Catalog", "НоменклатураПрисоединенныеФайлы", "Присоединённые файлы", attrs=[]),
    Obj("Document", "ЗаказПокупателя", "Заказ клиента",
        attrs=[("Контрагент", "Покупатель", ref("Catalog", "Контрагенты")), ("Склад", "Склад", ref("Catalog", "Склады")), ("Срочный", "Срочный", "xs:boolean"), ("ДатаОтгрузки", "Дата отгрузки", "xs:dateTime")],
        tabs=[("Товары", [("Номенклатура", "Номенклатура", ref("Catalog", "Номенклатура")), ("Количество", "Количество", NUM), ("Цена", "Цена", NUM)])],
        forms={"ФормаДокумента": FORM_DOC, "ФормаСписка": FORM_LIST},
        props="<Posting>Allow</Posting>" + items("BasedOn", ["Catalog.Договоры"]) + items("RegisterRecords", ["AccumulationRegister.ТоварыНаСкладах", "AccountingRegister.Хозрасчетный"])
              + "<DefaultObjectForm>Document.ЗаказПокупателя.Form.ФормаДокумента</DefaultObjectForm><DefaultListForm>Document.ЗаказПокупателя.Form.ФормаСписка</DefaultListForm>",
        modules={"Ext/ObjectModule.bsl": "Процедура ОбработкаПроведения(Отказ, РежимПроведения)\n\tРаботаСЗаказами.ОбработатьЗаказ(ЭтотОбъект, Отказ);\n\tДвижения.ТоварыНаСкладах.Записывать = Истина;\nКонецПроцедуры\n",
                 "Ext/ManagerModule.bsl": "", "Forms/ФормаДокумента/Ext/Form/Module.bsl": M_FORM, "Forms/ФормаСписка/Ext/Form/Module.bsl": ""}),
    Obj("Document", "Оплата", "Оплата", attrs=[("Сумма", "Сумма", NUM)]),
    Obj("Enum", "ВидыЦен", "Виды цен", values=[("Оптовая", "Оптовая цена"), ("Розничная", "Розничная цена")], modules={"Ext/ManagerModule.bsl": ""}),
    Obj("Report", "АнализПродаж", "Анализ продаж", attrs=[("Период", "Период", "xs:dateTime")], templates=["ОсновнаяСхема"], forms={"ФормаОтчета": simple_form("Отчета")},
        props="<MainDataCompositionSchema>Report.АнализПродаж.Template.ОсновнаяСхема</MainDataCompositionSchema>", modules={"Ext/ObjectModule.bsl": ""}),
    Obj("Report", "СписокДолгов", "Список долгов", attrs=[("Дата", "Дата", "xs:dateTime")]),
    Obj("DataProcessor", "ЗагрузкаЦен", "Загрузка цен", attrs=[("ИмяФайла", "Имя файла", STR)], forms={"Форма": simple_form("Загрузки")}, modules={"Ext/ObjectModule.bsl": "", "Ext/ManagerModule.bsl": ""}),
    Obj("InformationRegister", "ЦеныНоменклатуры", "Цены номенклатуры", dims=[("Номенклатура", "Номенклатура", ref("Catalog", "Номенклатура")), ("ВидЦены", "Вид цены", ref("Enum", "ВидыЦен"))],
        res=[("Цена", "Цена", NUM)], attrs=[("Комментарий", "Комментарий", STR)], modules={"Ext/RecordSetModule.bsl": ""},
        props="<InformationRegisterPeriodicity>Day</InformationRegisterPeriodicity><WriteMode>Independent</WriteMode>"),
    Obj("AccumulationRegister", "ТоварыНаСкладах", "Товары на складах", dims=[("Склад", "Склад", ref("Catalog", "Склады")), ("Номенклатура", "Номенклатура", ref("Catalog", "Номенклатура"))],
        res=[("Количество", "Количество", NUM)], modules={"Ext/RecordSetModule.bsl": ""}, props="<RegisterType>Balance</RegisterType>"),
    Obj("AccountingRegister", "Хозрасчетный", "Хозрасчётный", dims=[("Организация", "Организация", STR)], res=[("Сумма", "Сумма", NUM)], modules={"Ext/RecordSetModule.bsl": ""},
        props="<ChartOfAccounts>ChartOfAccounts.Хозрасчетный</ChartOfAccounts><Correspondence>true</Correspondence>"),
    Obj("CalculationRegister", "Начисления", "Начисления", dims=[("Сотрудник", "Сотрудник", STR)], res=[("Результат", "Результат", NUM)], modules={"Ext/RecordSetModule.bsl": ""},
        kids="<Recalculation>ПерерасчетНачислений</Recalculation>", props="<ChartOfCalculationTypes>ChartOfCalculationTypes.ОсновныеНачисления</ChartOfCalculationTypes><Periodicity>Month</Periodicity>"),
    Obj("ChartOfAccounts", "Хозрасчетный", "План счетов", attrs=[("Комментарий", "Комментарий", STR)], modules={"Ext/ObjectModule.bsl": ""},
        kids=child("AccountingFlag", "Количественный", "acc", typ("xs:boolean")) + child("ExtDimensionAccountingFlag", "Суммовой", "acc", typ("xs:boolean")),
        props="<ExtDimensionTypes>ChartOfCharacteristicTypes.ВидыСубконто</ExtDimensionTypes><MaxExtDimensionCount>3</MaxExtDimensionCount><CodeMask>@@@.@@</CodeMask>"),
    Obj("ChartOfCharacteristicTypes", "ВидыСубконто", "Виды субконто", modules={"Ext/ObjectModule.bsl": ""}, attrs=[("Обязательный", "Обязательный", "xs:boolean")],
        types=[ref("Catalog", "Контрагенты"), ref("Catalog", "Номенклатура")], props="<CharacteristicExtValues/>",
        extra={"Ext/Predefined.xml": predefined("PlanOfCharacteristicKind", pitem("Контрагенты", "00001", seed="cct", more=typ(ref("Catalog", "Контрагенты"))))}),
    Obj("ChartOfCalculationTypes", "ОсновныеНачисления", "Основные начисления", modules={"Ext/ObjectModule.bsl": ""}),
    Obj("ExchangePlan", "Филиалы", "Филиалы", attrs=[("Префикс", "Префикс", STR)], modules={"Ext/ObjectModule.bsl": ""}, props="<DistributedInfoBase>true</DistributedInfoBase>",
        extra={"Ext/Content.xml": HEAD + '<ExchangePlanContent xmlns="http://v8.1c.ru/8.3/xcf/extrnprops" xmlns:xs="http://www.w3.org/2001/XMLSchema" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" version="2.17">\n'
               "<Item><Metadata>Catalog.Контрагенты</Metadata><AutoRecord>Allow</AutoRecord></Item>\n<Item><Metadata>Document.ЗаказПокупателя</Metadata><AutoRecord>Deny</AutoRecord></Item>\n"
               "<Item><Metadata>Constant.ОсновнойСклад</Metadata><AutoRecord>Deny</AutoRecord></Item>\n</ExchangePlanContent>\n"}),
    Obj("BusinessProcess", "Согласование", "Согласование", attrs=[("Предмет", "Предмет", ref("Document", "ЗаказПокупателя"))], props="<Task>Task.ЗадачаИсполнителя</Task>", modules={"Ext/ObjectModule.bsl": ""}),
    Obj("Task", "ЗадачаИсполнителя", "Задача исполнителя", attrs=[("Важность", "Важность", STR)], modules={"Ext/ObjectModule.bsl": ""},
        kids=child("AddressingAttribute", "Исполнитель", "task", typ(ref("Catalog", "Контрагенты")) + "<AddressingDimension>InformationRegister.ЦеныНоменклатуры.Dimension.Номенклатура</AddressingDimension>"),
        props="<Addressing>InformationRegister.ЦеныНоменклатуры</Addressing>"),
    Obj("Constant", "ОсновнойСклад", "Основной склад", types=[ref("Catalog", "Склады")], modules={"Ext/ValueManagerModule.bsl": ""}),
    common_module("РаботаСЗаказами", M_ORDERS, "Работа с заказами"), common_module("ОбщегоНазначения", M_COMMON, "Общего назначения"), common_module("Сложный", M_TRICKY),
    Obj("CommonForm", "ФормаВопроса", "Форма вопроса", forms={"": simple_form("Вопроса")}, modules={"Ext/Form/Module.bsl": ""}, props="<FormType>Managed</FormType>"),
    Obj("CommonCommand", "ПоказатьОстатки", "Показать остатки", modules={"Ext/CommandModule.bsl": ""}, props="<Group>NavigationPanelImportant</Group>" + typ(ref("Catalog", "Номенклатура"), "CommandParameterType")),
    Obj("CommandGroup", "Печать", "Печать", props="<Representation>Auto</Representation><Category>FormCommandBar</Category>"),
    Obj("CommonTemplate", "МакетПечати", "Макет печати", props="<TemplateType>SpreadsheetDocument</TemplateType>"),
    Obj("CommonPicture", "Логотип", "Логотип", props="<AvailabilityForChoice>false</AvailabilityForChoice>"),
    Obj("DefinedType", "Владелец", "Владелец", types=[ref("Catalog", "Контрагенты"), "cfg:CatalogObject.Контрагенты", "cfg:DocumentObject.ЗаказПокупателя", STR]),
    Obj("HTTPService", "Обмен", "Обмен", modules={"Ext/Module.bsl": ""}, props="<RootURL>exchange</RootURL><ReuseSessions>AutoUse</ReuseSessions>",
        kids=child("URLTemplate", "Заказы", "http", "<Template>/orders/{id}</Template>", child("Method", "Получить", "http", "<HTTPMethod>GET</HTTPMethod><Handler>ЗаказыПолучить</Handler>")
                   + child("Method", "Записать", "http", "<HTTPMethod>POST</HTTPMethod><Handler>ЗаказыЗаписать</Handler>"))),
    Obj("WebService", "ОбменWS", "Обмен WS", modules={"Ext/Module.bsl": ""}, props="<Namespace>http://example.org/ws</Namespace>",
        kids=child("Operation", "GetOrder", "ws", "<XDTOReturningValueType>xs:string</XDTOReturningValueType><ProcedureName>ПолучитьЗаказ</ProcedureName>",
                   child("Parameter", "Номер", "ws", "<XDTOValueType>xs:string</XDTOValueType><TransferDirection>In</TransferDirection>"))),
    Obj("XDTOPackage", "ФорматОбмена", "Формат обмена", props="<Namespace>http://example.org/exchange</Namespace>"),
    Obj("SessionParameter", "ТекущийПользователь", "Текущий пользователь", types=[ref("Catalog", "Контрагенты")]),
    Obj("ScheduledJob", "ЗагрузкаКурсов", "Загрузка курсов", props="<MethodName>CommonModule.ОбщегоНазначения.ОкруглитьСумму</MethodName><Description>Загрузка</Description><Key/><Use>true</Use><Predefined>true</Predefined>",
        extra={"Ext/Schedule.xml": HEAD + '<JobSchedule xmlns="http://v8.1c.ru/8.3/xcf/extrnprops" xmlns:ent="http://v8.1c.ru/8.1/data/enterprise" version="2.17">\n'
               '<Schedule BeginDate="0001-01-01" BeginTime="04:35:00" RepeatPeriodInDay="0" DaysRepeatPeriod="1"><ent:WeekDays>1 3 5</ent:WeekDays><ent:Months>2 4</ent:Months>'
               '<ent:DetailedDailySchedules BeginTime="06:00:00" RepeatPeriodInDay="600"/><ent:DetailedDailySchedules BeginTime="18:30:00" RepeatPeriodInDay="0"/></Schedule>\n</JobSchedule>\n'}),
    Obj("Role", "Менеджер", "Менеджер", extra={"Ext/Rights.xml": HEAD + '<Rights xmlns="http://v8.1c.ru/8.2/roles" version="2.17"><object><name>Document.ЗаказПокупателя</name><right><name>Read</name><value>true</value></right></object></Rights>\n'}),
    Obj("FunctionalOption", "ВестиСклады", "Вести склады", props="<Location>Constant.ОсновнойСклад</Location><PrivilegedGetMode>true</PrivilegedGetMode><Content><xr:Object>Catalog.Склады</xr:Object></Content>"),
    Obj("FunctionalOptionsParameter", "ОрганизацияФО", "Организация", props="<Use><xr:Item xsi:type=\"xr:MDObjectRef\">Catalog.Контрагенты</xr:Item></Use>"),
    subscription("ПередЗаписьюЗаказа", ["cfg:DocumentObject.ЗаказПокупателя"], "BeforeWrite", "РаботаСЗаказами.ПередЗаписьюЗаказа"),
    subscription("ПриЗаписиЛюбогоСправочника", ["*cfg:CatalogObject"], "OnWrite", "ОбщегоНазначения.ПриЗаписиСправочника"),
    subscription("ПриЗаписиВладельца", ["cfg:DefinedType.Владелец"], "BeforeDelete", "ОбщегоНазначения.ПриЗаписиСправочника"),
    subscription("ПередЗаписьюЦен", ["cfg:InformationRegisterRecordSet.ЦеныНоменклатуры"], "BeforeWrite", "ОбщегоНазначения.ПриЗаписиСправочника"),
    Obj("DocumentJournal", "ЖурналПродаж", "Журнал продаж", forms={"ФормаСписка": simple_form("Журнала")}, modules={"Ext/ManagerModule.bsl": ""},
        props=items("RegisteredDocuments", ["Document.ЗаказПокупателя", "Document.Оплата"]), kids=child("Column", "Сумма", "jr", "<Indexing>DontIndex</Indexing>" + items("References", ["Document.Оплата.Attribute.Сумма"]))),
    Obj("SettingsStorage", "ХранилищеОтчетов", "Хранилище отчётов", forms={"ФормаСохранения": simple_form("Сохранения")}, modules={"Ext/ManagerModule.bsl": ""}),
    Obj("Style", "Основной", "Основной"), Obj("StyleItem", "ВажныйТекст", "Важный текст", props='<Type>Color</Type><Value xsi:type="v8ui:Color">#FF0000</Value>'),
    Obj("FilterCriterion", "ПоКонтрагенту", "По контрагенту", forms={"ФормаСписка": simple_form("Критерия")}, types=[ref("Catalog", "Контрагенты")], modules={"Ext/ManagerModule.bsl": ""},
        props=items("Content", ["Document.ЗаказПокупателя.Attribute.Контрагент"])),
    Obj("Sequence", "Партии", "Партии", modules={"Ext/RecordSetModule.bsl": ""}, props=items("Documents", ["Document.ЗаказПокупателя"]) + items("RegisterRecords", ["AccumulationRegister.ТоварыНаСкладах"]),
        kids=child("Dimension", "Склад", "seq", typ(ref("Catalog", "Склады")) + "<DocumentMap/><RegisterRecordsMap/>")),
    Obj("CommonAttribute", "Филиал", "Филиал", types=[STR], props="<Content>" + "".join(f"<xr:Item><xr:Metadata>{n}</xr:Metadata><xr:Use>{u}</xr:Use><xr:ConditionalSeparation/></xr:Item>" for n, u in COMMON_USE) + "</Content><AutoUse>DontUse</AutoUse>"),
    Obj("DocumentNumerator", "Единый", "Единый", props="<NumberType>String</NumberType><NumberLength>9</NumberLength><NumberPeriodicity>Year</NumberPeriodicity>"),
    Obj("WSReference", "СервисКурсов", "Сервис курсов", props="<LocationURL>http://example.org/rates?wsdl</LocationURL>"),
    Obj("ExternalDataSource", "СтараяБаза", "Старая база", props="<DataLockControlMode>Automatic</DataLockControlMode>"),
    Obj("Bot", "Помощник", "Помощник", modules={"Ext/Module.bsl": ""}, props="<Predefined>true</Predefined>"),
    Obj("IntegrationService", "Шина", "Шина", modules={"Ext/Module.bsl": ""}, props="<ExternalIntegrationServiceAddress>http://example.org/bus</ExternalIntegrationServiceAddress>",
        kids=child("IntegrationServiceChannel", "Входящие", "is", "<ExternalIntegrationServiceChannelName>in</ExternalIntegrationServiceChannelName><MessageDirection>Receive</MessageDirection>")),
    Obj("Language", "Русский", "Русский", props="<LanguageCode>ru</LanguageCode>"),
]
BY_NAME = {(o.kind, o.name): o for o in OBJECTS}

# Подсистемы: (имя, синоним, состав, вложенные)
SUBSYSTEMS: list[tuple] = [
    ("Продажи", "Продажи и клиенты", ["Document.ЗаказПокупателя", "Catalog.Контрагенты", "Catalog.Номенклатура", "CommonModule.РаботаСЗаказами"], [
        ("Розница", "Розничная торговля", ["Catalog.Контрагенты", "Catalog.Склады"], [("Касса", "Касса", ["Document.Оплата"], [])]),
        ("Администрирование", "Настройка продаж", ["Constant.ОсновнойСклад"], []),
    ]),
    ("Склад", "Склад", ["Catalog.Склады", "Catalog.Номенклатура", "AccumulationRegister.ТоварыНаСкладах", "AccountingRegister.Хозрасчетный"], []),
    ("Администрирование", "Администрирование", ["Role.Менеджер", "ScheduledJob.ЗагрузкаКурсов", "Bot.Помощник", "Catalog.НоменклатураПрисоединенныеФайлы", "ChartOfAccounts.Хозрасчетный"], []),
    # Техническое имя совпадает с названием вида: в полном имени это слово встретится дважды
    ("Закупки", "Закупки", [], [("Подсистема", "Заявки", [], [("Заявки", "Заявки поставщикам", ["Report.АнализПродаж"], [])])]),
]
CONFIG = {"name": "ПроверочнаяКонфигурация", "syn": "Проверочная конфигурация", "version": "3.1.4.15", "vendor": "Пример & Ко"}
CONFIG_MODULES = {"Ext/SessionModule.bsl": "", "Ext/ManagedApplicationModule.bsl": "", "Ext/ExternalConnectionModule.bsl": "", "Ext/OrdinaryApplicationModule.bsl": ""}


# ─────────────────────────────── выгрузка ─────────────────────────────────────

def object_xml(o: Obj) -> str:
    seed = f"{o.kind}.{o.name}."
    kids = ""
    for tag, rows in (("Resource", o.res), ("Attribute", o.attrs), ("Dimension", o.dims)):
        kids += "".join(child(tag, n, seed, typ(t), syn=s) for n, s, t in rows)
    kids += "".join(child("EnumValue", n, seed, syn=s) for n, s in o.values)
    for tab, rows in o.tabs:
        kids += child("TabularSection", tab, seed, "<ToolTip/>", "".join(child("Attribute", n, seed + tab, typ(t), syn=s) for n, s, t in rows))
    kids += o.kids
    kids += "".join(f"<Form>{n}</Form>" for n in o.forms if n) + "".join(f"<Template>{n}</Template>" for n in o.templates)
    kids += "".join(child("Command", n, seed, "<Group>FormNavigationPanelGoTo</Group>") for n in o.commands)
    types = typ(o.types) if o.types else ""
    return (HEAD + f'<MetaDataObject {NS}>\n<{o.kind} uuid="{uuid(seed)}"><Properties><Name>{o.name}</Name>{loc("Synonym", o.syn)}<Comment/>{types}{o.props}</Properties>'
            + (f"<ChildObjects>{kids}</ChildObjects>" if kids or o.kind in ("Catalog", "Document") else "") + f"</{o.kind}>\n</MetaDataObject>\n")


def module_text(path: str, text: str) -> str:
    return text or plain(path)


def object_files(o: Obj) -> dict[str, str]:
    out = {o.path + ".xml": object_xml(o)}
    for rel, text in o.modules.items():
        out[f"{o.path}/{rel}"] = module_text(f"{o.path}/{rel}", text)
    for name, xml in o.forms.items():
        if not name:
            out[f"{o.path}/Ext/Form.xml"] = xml
            continue
        out[f"{o.path}/Forms/{name}.xml"] = HEAD + f'<MetaDataObject {NS}>\n<Form uuid="{uuid(o.path + name)}"><Properties><Name>{name}</Name>{loc("Synonym", name)}<FormType>Managed</FormType></Properties></Form>\n</MetaDataObject>\n'
        out[f"{o.path}/Forms/{name}/Ext/Form.xml"] = xml
    for name in o.templates:
        out[f"{o.path}/Templates/{name}.xml"] = HEAD + f'<MetaDataObject {NS}>\n<Template uuid="{uuid(o.path + name)}"><Properties><Name>{name}</Name>{loc("Synonym", name)}<TemplateType>SpreadsheetDocument</TemplateType></Properties></Template>\n</MetaDataObject>\n'
    out |= {f"{o.path}/{rel}": text for rel, text in o.extra.items()}
    return out


def subsystem_files(tree: list[tuple], base: str = "Subsystems") -> dict[str, str]:
    out: dict[str, str] = {}
    for name, syn, content, kids in tree:
        nested = "".join(f"<Subsystem>{k[0]}</Subsystem>" for k in kids)
        out[f"{base}/{name}.xml"] = (HEAD + f'<MetaDataObject {NS}>\n<Subsystem uuid="{uuid(base + name)}"><Properties><Name>{name}</Name>{loc("Synonym", syn)}<Comment/><IncludeHelpInContents>true</IncludeHelpInContents>'
                                     f'<IncludeInCommandInterface>true</IncludeInCommandInterface><UseOneCommand>false</UseOneCommand><Explanation/><Picture/>{items("Content", content)}</Properties>'
                                     f"<ChildObjects>{nested}</ChildObjects></Subsystem>\n</MetaDataObject>\n")
        out |= subsystem_files(kids, f"{base}/{name}/Subsystems")
    return out


def configuration_xml(objects: list[Obj], subsystems: list[tuple], conf: dict[str, str] = CONFIG, more: str = "") -> str:
    kids = "".join(f"<Subsystem>{s[0]}</Subsystem>" for s in subsystems) + "".join(f"<{o.kind}>{o.name}</{o.kind}>" for o in objects)
    vendor = conf["vendor"].replace("&", "&amp;")
    return (HEAD + f'<MetaDataObject {NS}>\n<Configuration uuid="{uuid(conf["name"])}"><InternalInfo/><Properties><Name>{conf["name"]}</Name>{loc("Synonym", conf["syn"])}<Comment/>{more}'
            f'<ConfigurationExtensionCompatibilityMode>Version8_3_21</ConfigurationExtensionCompatibilityMode><DefaultRunMode>ManagedApplication</DefaultRunMode><ScriptVariant>Russian</ScriptVariant>'
            f'<Vendor>{vendor}</Vendor><Version>{conf["version"]}</Version></Properties><ChildObjects>{kids}</ChildObjects></Configuration>\n</MetaDataObject>\n')


def dump_files() -> dict[str, str]:
    """Все файлы основной эталонной выгрузки: {путь: текст}."""
    out = {"Configuration.xml": configuration_xml(OBJECTS, SUBSYSTEMS)}
    for o in OBJECTS:
        out |= object_files(o)
    out |= subsystem_files(SUBSYSTEMS)
    out |= {p: module_text(p, t) for p, t in CONFIG_MODULES.items()}
    return out


def ru_name(full: str) -> str:
    kind, _, name = full.partition(".")
    return f"{KINDS[kind].ru}.{name}"


TYPE_RU = {STR: "Строка", NUM: "Число", "xs:boolean": "Булево", "xs:dateTime": "Дата"}


def ru_type(types: str | list[str]) -> str:
    """Как ПредставлениеОписанияТипов в расширении: полные имена через запятую."""
    out = []
    for t in [types] if isinstance(types, str) else types:
        if t.startswith("cfg:") and "Ref." in t:
            kind, _, name = t[4:].partition("Ref.")
            out.append(f"{KINDS[kind].ru}.{name}")
        else:
            out.append(TYPE_RU.get(t, t))
    return ", ".join(out)


# ─────────────────────────────── расширение ───────────────────────────────────

EXT_CONF = {"name": "Доработки", "syn": "Доработки", "version": "1.0.1", "vendor": "Пример"}
EXT_MORE = ("<ObjectBelonging>Adopted</ObjectBelonging><ConfigurationExtensionPurpose>Customization</ConfigurationExtensionPurpose>"
            "<KeepMappingToExtendedConfigurationObjectsByIDs>true</KeepMappingToExtendedConfigurationObjectsByIDs><NamePrefix>др_</NamePrefix>")
M_EXT = '''&После("ОкруглитьСумму")
Функция др_ОкруглитьСумму(Значение)
	МаркерРасширения = 1;
	Возврат Значение;
КонецФункции
'''
FORM_EXT = form("Форма доработки", '<InputField name="др_Поле" id="1"><DataPath>Объект.др_Поле</DataPath></InputField>', '<Event name="OnOpen" callType="Before">др_ПриОткрытииПеред</Event><Event name="OnOpen" callType="After">др_ПриОткрытииПосле</Event>',
                '<Attribute name="Объект" id="1"><Type><v8:Type>cfg:DocumentObject.ЗаказПокупателя</v8:Type></Type><MainAttribute>true</MainAttribute></Attribute>',
                '<Command name="др_Печать" id="1"><Action callType="Before">др_ПечатьПеред</Action><Action callType="After">др_ПечатьПосле</Action></Command>')


def extension_files(prefix: str = "") -> dict[str, str]:
    mod = Obj("CommonModule", "ОбщегоНазначения", props="<ObjectBelonging>Adopted</ObjectBelonging>", modules={"Ext/Module.bsl": M_EXT})
    doc = Obj("Document", "ЗаказПокупателя", "Заказ клиента", props="<ObjectBelonging>Adopted</ObjectBelonging>", attrs=[("др_Поле", "Поле доработки", STR)], forms={"др_Форма": FORM_EXT})
    out = {"Configuration.xml": configuration_xml([mod, doc], [], EXT_CONF, EXT_MORE)}
    for o in (mod, doc):
        out |= object_files(o)
    return {prefix + k: v for k, v in out.items()}
