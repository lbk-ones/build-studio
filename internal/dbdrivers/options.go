package dbdrivers

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var (
	appLabel    = regexp.MustCompile(`^[\p{L}\p{N} _.()\-+]{1,128}$`)
	zoneName    = regexp.MustCompile(`^[A-Za-z0-9_:+\-]+(/[A-Za-z0-9_+\-]+)*$`)
	charsetName = regexp.MustCompile(`^[A-Za-z0-9_.\-]+$`)
	schemaNames = regexp.MustCompile(`^[\p{L}\p{N}_$]+(,[\p{L}\p{N}_$]+)*$`)
)

func validOption(name, value string) bool {
	switch name {
	case "applicationName", "ApplicationName", "clientProgramName", "appName":
		return appLabel.MatchString(value)
	case "currentSchema":
		return schemaNames.MatchString(value)
	case "serverTimezone", "connectionTimeZone":
		return zoneName.MatchString(value)
	case "characterEncoding", "CLIENT_LOCALE", "DB_LOCALE":
		return charsetName.MatchString(value)
	case "selectMethod":
		return value == "direct" || value == "cursor"
	case "datetimeParameterType":
		return value == "datetime" || value == "datetime2" || value == "datetimeoffset"
	case "stringtype":
		return value == "unspecified" || value == "varchar"
	case "MODE":
		return slices.Contains([]string{"REGULAR", "STRICT", "LEGACY", "DB2", "Derby", "HSQLDB", "MSSQLServer", "MariaDB", "MySQL", "Oracle", "PostgreSQL"}, value)
	case "tcpKeepAlive", "sendStringParametersAsUnicode", "useUnicode", "tinyInt1isBit", "useServerPrepStmts", "rewriteBatchedStatements", "foreign_keys", "compress":
		return value == "true" || value == "false"
	case "threadPoolSize":
		n, err := strconv.ParseUint(value, 10, 8)
		return err == nil && n > 0 && n <= 16
	case "defaultRowPrefetch", "fetchSize":
		n, err := strconv.ParseUint(value, 10, 16)
		return err == nil && n > 0 && n <= 1000
	default: // Timeouts and prepareThreshold are non-negative Java integers.
		_, err := strconv.ParseUint(value, 10, 31)
		return err == nil
	}
}

// ValidateOptions is called on profile save and again with the Agent's own
// resolved driver. Never trust a list of permitted keys supplied over the wire.
func ValidateOptions(driver Driver, options map[string]string) error {
	if len(options) == 0 {
		return nil
	}
	names := optionNames(driver)
	if len(options) > len(names) {
		return errors.New("当前驱动不支持这些 JDBC 参数")
	}
	for name, value := range options {
		if !slices.Contains(names, name) {
			return errors.New("当前驱动不支持此 JDBC 参数，请检查参数名称")
		}
		if len(value) == 0 || len(value) > 512 || strings.TrimSpace(value) != value || !validOption(name, value) {
			return fmt.Errorf("JDBC 参数 %s 的值无效", name)
		}
	}
	return nil
}

// JDBCConnection keeps validated preferences in the JDBC Properties object.
// Hive reads fetchSize as a URL session variable only. Insert the bounded
// decimal value before the final TLS flag checked by the worker.
func JDBCConnection(driver Driver, host string, port int, database string, ssl bool, options map[string]string) (string, map[string]string, error) {
	if err := ValidateOptions(driver, options); err != nil {
		return "", nil, err
	}
	url, err := JDBCURL(driver, host, port, database, ssl)
	if err != nil {
		return "", nil, err
	}
	props := maps.Clone(options)
	if templates.byID[driver.Engine].Protocol == "hive" && props["fetchSize"] != "" {
		url = strings.Replace(url, ";ssl=", ";fetchSize="+props["fetchSize"]+";ssl=", 1)
		delete(props, "fetchSize")
	}
	return url, props, nil
}
