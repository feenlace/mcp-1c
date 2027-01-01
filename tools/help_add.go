package tools

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/feenlace/mcp-1c/dump"
	"github.com/feenlace/mcp-1c/nativecheck"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// HelpCheckConfig is explicit operator authority. Model input cannot select a database or installed executable.
type HelpCheckConfig struct {
	PlatformExecutable string
	TargetFileDatabase string
	OutputRoot         string
	User, Password     string
}
type HelpAddRequest struct {
	dump.HelpPatchRequest
	Mode         string `json:"mode"`
	ArtifactPath string `json:"artifact_path,omitempty"`
}
type HelpAddResult struct {
	Patch dump.HelpPatchResult            `json:"patch"`
	Check nativecheck.ExternalCheckResult `json:"check"`
}

func HelpAddTool() *mcp.Tool {
	return &mcp.Tool{
		Name:  "help_add",
		Title: "Справка внешнего отчёта или обработки",
		Description: "Добавляет русскую справку к ExternalReport или ExternalDataProcessor в иерархической XML-выгрузке 2.20. Основной XML остаётся без изменений. " +
			"Укажите manifest_path, expected_source_sha256, language=ru и mode. Передайте либо текст в content, либо XML-фрагмент с разрешёнными тегами без атрибутов в html. Лимит составляет 256 КиБ. Текст в content экранируется. Для замены справки укажите overwrite=true. Прежние файлы сохраняются в резервной копии. " +
			"Режим patch работает без 1С. В режиме patch_and_check после записи Конфигуратор проверяет сборку по копии исходников. Настройте платформу, отдельную файловую базу с тестовыми данными и каталог сборки. Укажите artifact_path. Объект и код BSL не запускаются, интерфейс не открывается (ui_open_status=NOT_RUN). " +
			"Ошибка проверки не отменяет запись. Сверьте patch.status и check.native_check_status перед повторным вызовом.",
		InputSchema: json.RawMessage(`{
			"type":"object","additionalProperties":false,
			"properties":{
				"manifest_path":{"type":"string","description":"Путь к основному XML объекта относительно корня проекта."},
				"expected_source_sha256":{"type":"string","description":"Общий SHA-256 всех исходников объекта до записи. Включите основной XML и все файлы одноимённой папки, в том числе существующую справку. Возьмите пути от корня проекта с разделителем / и отсортируйте их по байтам UTF-8. Для каждого файла составьте запись UTF8(path) + NUL + fileSHA256 + LF. NUL и LF занимают по одному байту. Вычислите SHA-256 всех записей подряд. Хеши файлов и общий хеш запишите в виде 64 шестнадцатеричных символов в нижнем регистре."},
				"language":{"type":"string","enum":["ru"]},
				"content":{"type":"string"},"html":{"type":"string"},"overwrite":{"type":"boolean"},
				"mode":{"type":"string","enum":["patch","patch_and_check"]},
				"artifact_path":{"type":"string","description":"Для patch_and_check укажите новый путь относительно каталога сборки. Для отчёта нужен файл .erf, для обработки .epf."}
			},
			"required":["manifest_path","expected_source_sha256","language","mode"]
		}`),
	}
}

func NewHelpAddHandler(root string, config *HelpCheckConfig) mcp.ToolHandler {
	return WithToolErrors("Добавление справки не выполнено", func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		input, err := ParseHelpAddRequest(req.Params.Arguments)
		if err != nil {
			return nil, InvalidParams(err)
		}
		var patch dump.HelpPatchResult
		if err = ValidateHelpAddRequest(input); err == nil {
			if input.ManifestPath == "" {
				return nil, errors.New("Укажите manifest_path: относительный путь к основному XML объекта.")
			}
			if input.ExpectedSourceSHA256 == "" {
				return nil, errors.New("Укажите expected_source_sha256: хеш исходников объекта до изменения.")
			}
			patch, err = dump.PatchHelp(ctx, root, input.HelpPatchRequest)
		}
		result := HelpAddResult{Patch: patch, Check: nativecheck.ExternalCheckResult{NativeCheckStatus: "NOT_RUN", UIOpenStatus: "NOT_RUN", Stage: "source_patch", ReasonCode: "source_only"}}
		failed := err != nil
		if err != nil && patch.Status != "partial" {
			return nil, err
		}
		if !failed && input.Mode == "patch_and_check" {
			if config == nil {
				result.Check.NativeCheckStatus = "unavailable"
				result.Check.ReasonCode = "configure_explicit_platform_file_fixture_output_root"
				result.Check.Warnings = []string{"Настройте --native-check-platform, --native-check-file-db и --native-check-output-root. Перед повторным вызовом проверьте исходники, обновите expected_source_sha256 и выберите новый artifact_path. Для замены существующей справки требуется overwrite=true."}
				failed = true
			} else {
				result.Check, err = nativecheck.CheckExternal(ctx, nativecheck.ExternalCheckRequest{PlatformExecutable: config.PlatformExecutable, SourceRoot: root, ManifestPath: input.ManifestPath, SourceTreeSHA256: patch.Source.SourceTreeSHA256, Kind: patch.Source.Kind, TargetFileDatabase: config.TargetFileDatabase, OutputRoot: config.OutputRoot, ArtifactPath: input.ArtifactPath, User: config.User, Password: config.Password})
				failed = err != nil
			}
		}
		return helpAddResult(result, failed), nil
	})
}

// ParseHelpAddRequest reads the exact local help-add argument contract.
func ParseHelpAddRequest(raw json.RawMessage) (HelpAddRequest, error) {
	var input HelpAddRequest
	err := localArguments(raw, schemaArguments(HelpAddTool()), &input)
	return input, err
}

// ValidateHelpAddRequest checks the ordinary mode and artifact requirements.
func ValidateHelpAddRequest(input HelpAddRequest) error {
	if input.Mode != "patch" && input.Mode != "patch_and_check" {
		return errors.New("В mode укажите patch или patch_and_check.")
	}
	if input.Mode == "patch_and_check" && input.ArtifactPath == "" {
		return errors.New("Для patch_and_check укажите в artifact_path новый путь относительно каталога сборки.")
	}
	return nil
}

func helpAddResult(result HelpAddResult, failed bool) *mcp.CallToolResult {
	text := readableJSON(result)
	if failed {
		var heading string
		switch result.Patch.Status {
		case "partial":
			heading = "Не удалось завершить запись справки и полностью восстановить исходные файлы. Проверьте файлы и резервные копии."
		case "patched":
			heading = "Справка записана."
		case "unchanged":
			heading = "Справка уже совпадает с заданной."
		}
		switch result.Check.NativeCheckStatus {
		case "unavailable":
			heading += " Проверка в Конфигураторе недоступна."
		case "failed":
			heading += " Проверка сборки не пройдена."
		}
		text = heading + "\n\nРезультат изменения исходников и отдельной проверки:\n\n" + text
	}
	out := textResult(text)
	out.IsError = failed
	return out
}
