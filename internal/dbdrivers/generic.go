package dbdrivers

import (
	"errors"
	"regexp"
	"strings"
)

// A local generic driver supplies only the JDBC subprotocol. The endpoint,
// including the entire authority, stays under the normal Agent host policy.
var genericPrefix = regexp.MustCompile(`^jdbc:([A-Za-z][A-Za-z0-9.+-]{0,63})://$`)

func validGenericPrefix(prefix string) bool {
	match := genericPrefix.FindStringSubmatch(prefix)
	if match == nil {
		return false
	}
	protocol := strings.ToLower(match[1])
	switch protocol {
	case "file", "mem", "memory", "resource", "zip", "jar", "duckdb":
		return false
	}
	// Compare subprotocols, not just full prefixes. For example, Oracle
	// reserves jdbc:oracle: even though its network prefix also contains thin.
	for _, family := range families {
		name, _, _ := strings.Cut(strings.TrimPrefix(family.Prefix, "jdbc:"), ":")
		if strings.EqualFold(name, protocol) || family.engine == protocol || family.Protocol == protocol {
			return false
		}
	}
	return true
}

func genericURL(driver Driver, host string, port int, database string, ssl bool) (string, error) {
	if driver.Engine != "generic" || !validGenericPrefix(driver.URLPrefix) {
		return "", errors.New("通用 JDBC 驱动的网络协议前缀无效或已被内置驱动占用")
	}
	if ssl {
		return "", errors.New("通用 JDBC 驱动没有可验证的 TLS 配置，请使用支持 TLS 的专用驱动")
	}
	addr, err := endpoint(host, port)
	if err != nil {
		return "", err
	}
	if len(database) > 512 || database != "" && (!databaseName.MatchString(database) || database == "." || database == "..") {
		return "", errors.New("数据库名只允许字母、数字、点、下划线、短横线和美元符号")
	}
	return driver.URLPrefix + addr + "/" + database, nil
}
