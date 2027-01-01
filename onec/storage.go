package onec

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"unicode"
)

// GetStorageStructure fetches the live physical storage map for one metadata
// object using this client's transport, cancellation and response limits.
// Names are metadata identifiers, not physical table names or qualified paths.
func (c *Client) GetStorageStructure(ctx context.Context, objectType, objectName string) (*StorageStructure, error) {
	if objectType == "" || objectName == "" {
		return nil, fmt.Errorf("Укажите вид объекта в object_type и имя в object_name.")
	}
	prefix := storageMetadataPrefix(objectType)
	if prefix == "" {
		return nil, fmt.Errorf("unsupported storage object_type: %q", objectType)
	}
	for i, r := range objectName {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return nil, fmt.Errorf("object_name must be a metadata identifier: letters, digits and underscore; the first character cannot be a digit")
		}
	}

	endpoint := "/storage/" + url.PathEscape(objectType) + "/" + url.PathEscape(objectName)
	var st StorageStructure
	if err := c.Get(ctx, endpoint, &st); err != nil {
		return nil, err
	}
	if !strings.EqualFold(st.Name, objectName) || !strings.EqualFold(st.FullName, prefix+"."+st.Name) || st.Tables == nil {
		return nil, fmt.Errorf("Проверьте данные от 1С. Нужны name и full_name выбранного объекта и массив tables.")
	}
	for _, table := range st.Tables {
		if table.StorageName == "" || table.Fields == nil || table.Indexes == nil {
			return nil, fmt.Errorf("Проверьте данные от 1С. У каждой таблицы должны быть имя storage_name и массивы fields и indexes.")
		}
		for _, field := range table.Fields {
			if field.StorageName == "" {
				return nil, fmt.Errorf("Проверьте данные от 1С. У поля таблицы отсутствует storage_name.")
			}
		}
		for _, index := range table.Indexes {
			if index.Fields == nil {
				return nil, fmt.Errorf("Проверьте данные от 1С. У индекса отсутствует массив fields.")
			}
		}
	}
	return &st, nil
}

func storageMetadataPrefix(objectType string) string {
	switch objectType {
	case "Catalog":
		return "Справочник"
	case "Document":
		return "Документ"
	case "Enum":
		return "Перечисление"
	case "InformationRegister":
		return "РегистрСведений"
	case "AccumulationRegister":
		return "РегистрНакопления"
	case "AccountingRegister":
		return "РегистрБухгалтерии"
	case "CalculationRegister":
		return "РегистрРасчета"
	case "ChartOfAccounts":
		return "ПланСчетов"
	case "ChartOfCharacteristicTypes":
		return "ПланВидовХарактеристик"
	case "ChartOfCalculationTypes":
		return "ПланВидовРасчета"
	case "ExchangePlan":
		return "ПланОбмена"
	case "BusinessProcess":
		return "БизнесПроцесс"
	case "Task":
		return "Задача"
	case "DataProcessor":
		return "Обработка"
	case "Report":
		return "Отчет"
	case "DefinedType":
		return "ОпределяемыйТип"
	default:
		return ""
	}
}
