package dbdrivers

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"strings"
)

// Only this build-time lockfile supplies network coordinates. An Agent cannot
// be told to download a different artifact by a controller or local.json.
//
//go:embed artifacts.json
var lockfile []byte

type artifact struct {
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256"`

	coordinate string // group:artifact:version[:classifier] for Maven Central
	local      string // filename for a locally supplied JAR
}

func (a artifact) filename() string {
	if a.local != "" {
		return a.local
	}
	return a.SHA256 + ".jar"
}

func (a artifact) path() string {
	parts := strings.Split(a.coordinate, ":")
	return strings.ReplaceAll(parts[0], ".", "/") + "/" + parts[1] + "/" + parts[2] + "/" + strings.Join(parts[1:], "-") + ".jar"
}

type entry struct {
	Driver
	files []artifact
}

type family struct {
	engine, name, class, prefix string
	port                        int
	kind, detail, coordinate    string
	versions                    []string
}

// The first driver of each engine is the default. The port may differ between
// protocols of the same engine, for example Doris FE and Flight SQL.
var families = []family{
	{"mysql", "MySQL Connector/J", "com.mysql.cj.jdbc.Driver", "jdbc:mysql://", 3306, "native", "MySQL 官方 JDBC 驱动", "com.mysql:mysql-connector-j", []string{"9.7.0", "8.4.0", "26.10.0"}},
	{"mariadb", "MariaDB Connector/J", "org.mariadb.jdbc.Driver", "jdbc:mariadb://", 3306, "native", "MariaDB 官方 JDBC 驱动", "org.mariadb.jdbc:mariadb-java-client", []string{"3.5.11", "4.0.0"}},
	{"postgresql", "PostgreSQL · pgJDBC", "org.postgresql.Driver", "jdbc:postgresql://", 5432, "native", "PostgreSQL 官方 JDBC 驱动，数据库名留空时默认与用户名相同", "org.postgresql:postgresql", []string{"42.7.15", "42.5.7"}},
	{"h2", "H2 JDBC", "org.h2.Driver", "jdbc:h2:", 0, "native", "Agent 本地文件（库名可省略 .mv.db）或 :memory:", "com.h2database:h2", []string{"2.5.252", "2.4.240", "2.3.232"}},
	{"sqlite", "SQLite JDBC", "org.sqlite.JDBC", "jdbc:sqlite:", 0, "native", "Xerial SQLite JDBC，含原生库，支持 Agent 本地文件或 :memory:", "org.xerial:sqlite-jdbc", []string{"3.55.0.0", "3.53.4.0"}},
	{"oracle", "Oracle JDBC Thin", "oracle.jdbc.OracleDriver", "jdbc:oracle:thin:@//", 1521, "native", "Oracle Thin，数据库填写服务名（Service Name）", "com.oracle.database.jdbc:ojdbc11", []string{"23.26.4.0.0", "21.24.0.0"}},
	{"db2", "IBM Data Server Driver", "com.ibm.db2.jcc.DB2Driver", "jdbc:db2://", 50000, "native", "IBM JCC Type 4，适用于 Db2 LUW", "com.ibm.db2:jcc", []string{"12.1.5.0", "11.5.9.0"}},
	{"sqlserver", "Microsoft JDBC Driver", "com.microsoft.sqlserver.jdbc.SQLServerDriver", "jdbc:sqlserver://", 1433, "native", "Microsoft SQL Server，使用实例 TCP 端口", "com.microsoft.sqlserver:mssql-jdbc", []string{"13.6.3.jre11", "12.10.2.jre11"}},
	{"doris", "Doris · MySQL Connector/J", "com.mysql.cj.jdbc.Driver", "jdbc:mysql://", 9030, "compatible", "Doris 官方推荐的 FE MySQL 协议，适用于元数据浏览和日常操作", "com.mysql:mysql-connector-j", []string{"9.7.0", "8.4.0"}},
	{"doris", "Doris · Apache Arrow Flight SQL JDBC", "org.apache.arrow.driver.jdbc.ArrowFlightJdbcDriver", "jdbc:arrow-flight-sql://", 8070, "native", "Doris 原生 Flight SQL 协议。填写 FE 的 arrow_flight_sql_port，Agent 须能访问 FE 和 BE 公告的 Flight 地址及端口", "org.apache.arrow:flight-sql-jdbc-driver", []string{"20.0.0", "18.3.0"}},
	{"starrocks", "StarRocks Connector/J", "com.starrocks.cj.jdbc.Driver", "jdbc:starrocks://", 9030, "native", "StarRocks 官方驱动，支持 database 或 catalog.database", "com.starrocks:starrocks-connector-j", []string{"1.1.2", "1.1.1"}},
	{"opengauss", "openGauss JDBC", "org.opengauss.Driver", "jdbc:opengauss://", 5432, "native", "openGauss 官方 -og 构建，使用 org.opengauss 命名空间", "org.opengauss:opengauss-jdbc", []string{"7.0.0-og", "6.0.6-og"}},
	{"clickhouse", "ClickHouse JDBC", "com.clickhouse.jdbc.ClickHouseDriver", "jdbc:clickhouse://", 8123, "native", "ClickHouse 官方 HTTP 驱动，HTTPS 通常使用 8443 端口", "com.clickhouse:clickhouse-jdbc", []string{"0.11.3", "0.9.9"}},
	{"hive", "Apache Hive JDBC", "org.apache.hive.jdbc.HiveDriver", "jdbc:hive2://", 10000, "native", "HiveServer2 二进制协议，默认库 default。4.2.1 需要 JDK 21+，4.1.0 支持 JDK 17+", "org.apache.hive:hive-jdbc", []string{"4.2.1", "4.1.0"}},
	{"iris", "InterSystems IRIS JDBC", "com.intersystems.jdbc.IRISDriver", "jdbc:IRIS://", 1972, "native", "InterSystems 官方驱动，数据库字段填写命名空间，默认为 USER。下载或使用前请确认许可 https://www.intersystems.com/IERTU/", "com.intersystems:intersystems-jdbc", []string{"3.11.1", "3.11.0"}},
	{"dm", "DM JDBC", "dm.jdbc.driver.DmDriver", "jdbc:dm://", 5236, "native", "达梦 DmJdbcDriver18，数据库可填写默认模式名", "com.dameng:DmJdbcDriver18", []string{"8.1.3.140", "8.1.3.62"}},
	{"kingbase", "KingbaseES JDBC", "com.kingbase8.Driver", "jdbc:kingbase8://", 54321, "native", "人大金仓 KingbaseES 官方驱动", "cn.com.kingbase:kingbase8", []string{"9.0.1", "8.6.1"}},
	{"gbase", "GBase 8s JDBC", "com.gbasedbt.jdbc.Driver", "jdbc:gbasedbt-sqli://", 9088, "native", "南大通用 GBase 8s，使用 SQLI 协议", "com.gbasedbt:jdbc", []string{"3.6.5.218", "3.6.5.21"}},
	{"shenzhou", "神通 Oscar JDBC", "com.oscar.Driver", "jdbc:oscar://", 2003, "native", "神舟通用官方 oscarJDBC8", "com.shentongdata:oscarJDBC8", []string{"4.1.152"}},
	{"vastbase", "Vastbase JDBC", "cn.com.vastbase.Driver", "jdbc:vastbase://", 5432, "native", "海量数据原生 Vastbase 命名空间（v 构建）", "cn.com.vastdata:vastbase-jdbc", []string{"2.16.1v", "2.15v"}},
	{"oceanbase", "OceanBase Connector/J", "com.oceanbase.jdbc.Driver", "jdbc:oceanbase://", 2881, "native", "OceanBase 官方驱动，默认 MySQL 租户。ODP 通常使用 2883 端口", "com.oceanbase:oceanbase-client", []string{"2.4.19", "2.4.17"}},
	{"gaussdb", "GaussDB JDBC", "com.huawei.gaussdb.jdbc.Driver", "jdbc:gaussdb://", 8000, "native", "华为云 GaussDB 官方 JDBC，标准构建需 Java 17+，另提供 JDK 7 兼容构建", "com.huaweicloud.gaussdb:gaussdbjdbc", []string{"506.0.0.b058", "506.0.0.b058-jdk7"}},
	{"tidb", "TiDB · MySQL Connector/J", "com.mysql.cj.jdbc.Driver", "jdbc:mysql://", 4000, "compatible", "PingCAP 官方文档推荐的 MySQL Connector/J", "com.mysql:mysql-connector-j", []string{"9.7.0", "8.4.0"}},
}

func (f family) dependencies(version string) []string {
	main := f.coordinate + ":" + version
	switch f.coordinate {
	case "org.apache.hive:hive-jdbc":
		return []string{main + ":standalone"}
	case "org.postgresql:postgresql":
		if version == "42.5.7" {
			return []string{main, "org.checkerframework:checker-qual:3.5.0"}
		}
		return []string{main, "org.checkerframework:checker-qual:3.55.1"}
	case "com.clickhouse:clickhouse-jdbc":
		return []string{main + ":all", "org.slf4j:slf4j-api:2.0.20", "org.slf4j:slf4j-nop:2.0.20"}
	case "com.mysql:mysql-connector-j", "com.starrocks:starrocks-connector-j":
		protobuf := "4.37.1"
		if version == "8.4.0" {
			protobuf = "3.25.9"
		}
		return []string{main, "com.google.protobuf:protobuf-java:" + protobuf}
	}
	return []string{main}
}

var builtin = buildCatalog()

func buildCatalog() []entry {
	var locked map[string]artifact
	if err := json.Unmarshal(lockfile, &locked); err != nil {
		panic(err)
	}
	var entries []entry
	for _, family := range families {
		for _, version := range family.versions {
			e := entry{Driver: Driver{
				ID: family.engine + "@" + version, Engine: family.engine, Name: family.name,
				Version: version, Class: family.class, URLPrefix: family.prefix,
				Kind: family.kind, Port: family.port, Detail: family.detail,
				RequiredJava: 17,
			}}
			if e.ID == "hive@4.2.1" {
				e.RequiredJava = 21
			}
			for _, coord := range family.dependencies(version) {
				file, ok := locked[coord]
				if !ok {
					panic(fmt.Sprintf("missing JDBC artifact %q", coord))
				}
				file.coordinate = coord
				e.Size += file.Size
				e.files = append(e.files, file)
			}
			entries = append(entries, e)
		}
	}
	return entries
}

func Builtins() []Driver {
	list := make([]Driver, len(builtin))
	for i := range builtin {
		list[i] = builtin[i].Driver
	}
	return list
}
