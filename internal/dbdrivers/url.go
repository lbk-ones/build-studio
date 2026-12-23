package dbdrivers

import (
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	dnsLabel     = regexp.MustCompile(`^[A-Za-z0-9_](?:[A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?$`)
	databaseName = regexp.MustCompile(`^[\p{L}\p{N}_$.-]+$`)
	hiveName     = regexp.MustCompile(`^[\p{L}\p{N}_]+$`)
)

func endpoint(host string, port int) (string, error) {
	if port < 1 || port > 65535 {
		return "", errors.New("端口必须为 1 到 65535 的整数")
	}
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") && strings.Contains(host, ":") {
		host = host[1 : len(host)-1]
	}
	if ip, err := netip.ParseAddr(host); err == nil && ip.Zone() == "" {
		return net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil
	}
	if len(host) > 253 {
		return "", errors.New("主机名过长")
	}
	for _, part := range strings.Split(strings.TrimSuffix(host, "."), ".") {
		if !dnsLabel.MatchString(part) {
			return "", errors.New("请填写有效的主机名或 IP 地址")
		}
	}
	return net.JoinHostPort(host, strconv.Itoa(port)), nil
}

// H2BaseName normalizes H2's physical suffix before both filesystem checks
// and URL construction. It is idempotent even for repeated or mixed-case suffixes.
func H2BaseName(name string) string {
	const ext = ".mv.db"
	for len(name) >= len(ext) && strings.EqualFold(name[len(name)-len(ext):], ext) {
		name = name[:len(name)-len(ext)]
	}
	return name
}

// ValidateFilePath prevents file paths from introducing URI schemes or JDBC options.
func ValidateFilePath(database string) error {
	volume := filepath.VolumeName(database)
	path := database[len(volume):]
	if !utf8.ValidString(database) || !filepath.IsAbs(database) ||
		(volume != "" && (len(volume) != 2 || volume[1] != ':')) ||
		strings.HasPrefix(path, "//") || strings.HasPrefix(path, `\\`) ||
		strings.ContainsAny(path, `:;?#%&*|="`) || strings.IndexFunc(path, unicode.IsControl) >= 0 ||
		strings.TrimSpace(database) != database || filepath.Clean(database) != filepath.FromSlash(database) ||
		filepath.Dir(database) == filepath.Clean(database) || (filepath.Separator == '/' && strings.Contains(path, `\`)) {
		return errors.New("仅支持本地绝对路径或 :memory:，不能附带 JDBC 参数")
	}
	return nil
}

func fileURL(engine, database string) (string, error) {
	if database == ":memory:" {
		if engine == "h2" {
			return "jdbc:h2:mem:buildstudio", nil
		}
		if engine == "duckdb" {
			return "jdbc:duckdb:", nil
		}
		return "jdbc:sqlite::memory:", nil
	}
	if err := ValidateFilePath(database); err != nil {
		return "", err
	}
	if engine == "sqlite" || engine == "duckdb" {
		return "jdbc:" + engine + ":" + database, nil
	}
	database = H2BaseName(database)
	if database == "" || strings.TrimSpace(database) != database || filepath.Clean(database) != filepath.FromSlash(database) || filepath.Dir(database) == filepath.Clean(database) {
		return "", errors.New("H2 数据库文件名无效")
	}
	return "jdbc:h2:file:" + filepath.ToSlash(database), nil
}

// JDBCURL builds a connection string from discrete fields. It never accepts
// user-specified JDBC properties, connection strings, credentials or SQL.
func JDBCURL(driver Driver, host string, port int, database string, ssl bool) (string, error) {
	if driver.Engine == "generic" {
		return genericURL(driver, host, port, database, ssl)
	}
	prefix, protocolID := "", ""
	for _, f := range families {
		if f.engine == driver.Engine && (driver.URLPrefix == "" || driver.URLPrefix == f.Prefix) {
			prefix, protocolID = f.Prefix, f.Protocol
			break
		}
	}
	if prefix == "" {
		return "", errors.New("未支持的 JDBC 驱动协议")
	}
	policy := templates.Protocols[protocolID]
	if policy.File {
		if ssl {
			return "", errors.New("本地文件数据库不支持 TLS 连接")
		}
		return fileURL(protocolID, database)
	}
	addr, err := endpoint(host, port)
	if err != nil {
		return "", err
	}
	if protocolID == "trino" {
		if database != "" {
			parts := strings.Split(database, "/")
			for _, part := range parts {
				if len(parts) > 2 || len(part) > 512 || !databaseName.MatchString(part) || part == "." || part == ".." {
					return "", errors.New("Trino 需要填写 catalog 或 catalog/schema")
				}
			}
			addr += "/" + database
		}
		return prefix + addr + "?SSL=" + strconv.FormatBool(ssl), nil
	}
	irisSystem := protocolID == "iris" && strings.EqualFold(database, "%SYS")
	if len(database) > 512 || (database != "" && !irisSystem && (!databaseName.MatchString(database) || database == "." || database == "..")) {
		return "", errors.New("数据库名只允许字母、数字、点、下划线、短横线和美元符号")
	}
	if database == "" && policy.RequiredDatabase {
		return "", errors.New("该驱动需要填写数据库名或服务名")
	}
	base := prefix + addr
	if ssl && !policy.TLS {
		return "", errors.New("该驱动未配置可验证的 TLS 连接，请使用支持 TLS 的驱动")
	}
	switch protocolID {
	case "hive":
		if database == "" {
			database = "default"
		}
		if !hiveName.MatchString(database) {
			return "", errors.New("Hive 数据库名只允许字母、数字和下划线")
		}
		return base + "/" + database + ";ssl=" + strconv.FormatBool(ssl), nil
	case "iris":
		if database == "" {
			database = "USER"
		}
		if ssl {
			return base + "/" + database + "/:::true", nil
		}
	case "flight":
		// Flight SQL selects the database using USE on the worker connection.
		return base + "?useEncryption=" + strconv.FormatBool(ssl) + "&disableCertificateVerification=false", nil
	case "mysql":
		if WorkerEngine(driver.Engine) == "starrocks" && database != "" {
			if !strings.Contains(database, ".") {
				database = "default_catalog." + database
			}
			catalog, db, _ := strings.Cut(database, ".")
			if catalog == "" || db == "" || strings.Contains(db, ".") {
				return "", errors.New("StarRocks 数据库需填写 database 或 catalog.database")
			}
		}
		mode := "DISABLED"
		if ssl {
			mode = "VERIFY_IDENTITY"
		}
		return base + "/" + database + "?sslMode=" + mode + "&allowLoadLocalInfile=false&allowUrlInLocalInfile=false", nil
	case "mariadb":
		mode := "disable"
		if ssl {
			mode = "verify-full"
		}
		return base + "/" + database + "?sslMode=" + mode + "&allowLocalInfile=false", nil
	case "oracle":
		if ssl {
			return "jdbc:oracle:thin:@tcps://" + addr + "/" + database + "?ssl_server_dn_match=true", nil
		}
	case "db2":
		if ssl {
			return base + "/" + database + ":sslConnection=true;sslClientHostnameValidation=BASIC;", nil
		}
	case "sqlserver":
		if database != "" {
			base += ";databaseName=" + database
		}
		return base + ";encrypt=" + strconv.FormatBool(ssl) + ";trustServerCertificate=false", nil
	case "postgresql":
		mode := "disable"
		if ssl {
			mode = "verify-full"
		}
		return base + "/" + database + "?sslmode=" + mode, nil
	case "oceanbase":
		return base + "/" + database + "?useSSL=" + strconv.FormatBool(ssl) + "&trustServerCertificate=false&disableSslHostnameVerification=false&allowLocalInfile=false", nil
	case "clickhouse":
		if ssl {
			return "jdbc:clickhouse:https://" + addr + "/" + database + "?ssl=true&sslmode=strict", nil
		}
	case "dm":
		if database != "" {
			base += "?schema=" + database
		}
		return base, nil
	case "gbase":
		// SQLI requires DELIMIDENT for double-quoted identifiers.
		return base + "/" + database + ":DELIMIDENT=Y", nil
	}
	return base + "/" + database, nil
}
