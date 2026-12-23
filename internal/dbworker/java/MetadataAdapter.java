import java.sql.*;
import java.util.*;
import java.util.regex.*;

// Bind providers once per connection. Standard JDBC is the default for
// relations and members, and information_schema for other SQL objects.
record MetadataAdapter(String engine, Reader catalogs, Reader schemas, Reader tables,
                       Reader columns, ObjectCatalog.Reader objects, Reader viewDependencies) {
    @FunctionalInterface interface Reader { void load(Metadata m) throws SQLException; }
    private static final Pattern VERSION = Pattern.compile("^[vV]?(\\d{1,4})\\.(\\d{1,4})(?:\\.(\\d{1,4}))?");

    static MetadataAdapter forEngine(String engine) {
        Reader catalogs = m -> {
            if (m.db.usesCatalog()) m.select("SHOW DATABASES", row -> m.addCatalog(row.getString(1)));
            else m.addCatalog(m.db.catalog);
        };
        Reader schemas = m -> { if (!m.db.usesCatalog()) m.jdbcSchemas(); };
        Reader tables = DbSession.isMySQL(engine) ? Metadata::mysqlTables : Metadata::jdbcTables;
        Reader columns = Metadata::jdbcColumns;
        ObjectCatalog.Reader objects = ObjectCatalog::standard;
        Reader dependencies = m -> {};
        switch (engine) {
            case "generic" -> objects = ObjectCatalog::jdbcRoutines;
            case "postgresql" -> {
                schemas = m -> Postgres.objects(m,true);
                tables = m -> Postgres.objects(m,false);
                objects = ObjectCatalog::postgres;
                dependencies = Postgres::viewDependencies;
            }
            case "sqlite" -> {
                catalogs = m -> m.select("PRAGMA database_list", row -> m.addCatalog(row.getString(2)));
                tables = Metadata::sqliteTables;
                columns = Metadata::sqliteColumns;
                objects = ObjectCatalog::sqlite;
            }
            case "h2" -> objects = ObjectCatalog::h2;
            case "duckdb","trino" -> {
                catalogs = Metadata::jdbcCatalogs;
                schemas = m -> {
                    if (m.catalog.isEmpty()) return;
                    try (ResultSet rs = m.db.conn.getMetaData().getSchemas(m.catalog,"%")) {
                        m.eachRow(rs, row -> m.add(m.catalog,row.getString(1),row.getString(1),"SCHEMA",""));
                    }
                };
                // Trino can connect without a default catalog. Avoid querying
                // every connector or assigning its tables to an empty catalog.
                tables = m -> {
                    if (m.catalog.isEmpty() || m.schema.isEmpty()) throw new SQLException("请先选择目录和模式");
                    m.jdbcTables();
                };
                if (engine.equals("duckdb")) objects = ObjectCatalog::duckdb;
            }
            case "oracle","dm" -> objects = ObjectCatalog::oracle;
            case "iris" -> {
                // SQLUser is usable before its first table appears in getSchemas().
                schemas = m -> m.jdbcSchemas(true);
                objects = ObjectCatalog::iris;
            }
            case "db2" -> objects = ObjectCatalog::db2;
            case "gbase","shenzhou" -> objects = ObjectCatalog::vendorRoutines;
            case "sqlserver" -> {
                catalogs = Metadata::jdbcCatalogs;
                schemas = Metadata::sqlServerSchemas;
                objects = ObjectCatalog::sqlServer;
            }
            case "clickhouse" -> {
                tables = Metadata::clickhouseTables;
                columns = Metadata::clickhouseColumns;
                objects = ObjectCatalog::clickhouse;
            }
            case "hive" -> {
                tables = Hive::tables;
                columns = Hive::columns;
                objects = ObjectCatalog::showFunctions;
            }
            case "doris","starrocks" -> {
                schemas = Metadata::analyticCatalogs;
                catalogs = Metadata::analyticDatabases;
                columns = Metadata::analyticColumns;
                objects = ObjectCatalog::showFunctions;
            }
        }
        return new MetadataAdapter(engine,catalogs,schemas,tables,columns,objects,dependencies);
    }

    // Do not enumerate schemas on connect. Only an explicit negative from
    // both JDBC flags suppresses the picker when no schema is active.
    static boolean schemaSupported(DatabaseMetaData md) {
        return md == null || DbSession.optional(md::supportsSchemasInDataManipulation,true)
            || DbSession.optional(md::supportsSchemasInTableDefinitions,true);
    }

    // Read session state without changing it when browsing a different catalog.
    String currentNamespace(Connection connection) {
        String sql = switch (engine) {
            case "doris" -> "SELECT CURRENT_CATALOG()";
            case "starrocks" -> "SELECT CATALOG()";
            case "oracle" -> "SELECT SYS_CONTEXT('USERENV','CON_NAME') FROM DUAL "+
                "WHERE SYS_CONTEXT('USERENV','CON_ID') <> '0'";
            default -> "";
        };
        if (sql.isEmpty()) return "";
        return DbSession.optional(() -> {
            try (Statement stmt = connection.createStatement(); ResultSet rs = stmt.executeQuery(sql)) {
                return rs.next() ? rs.getString(1) : "";
            }
        },"");
    }

    // Candidates are supplied by the Agent's own manifest. Never widen the
    // set based on driver data, or infer absence from an empty object list.
    Set<String> discover(DbSession db, String[] candidates, String version) {
        Set<String> kinds = new LinkedHashSet<>(Arrays.asList(candidates));
        switch (engine) {
            case "generic" -> {
                DatabaseMetaData md = DbSession.optional(db.conn::getMetaData,null);
                if (md != null) ObjectCatalog.filterJDBC(md,kinds);
            }
            case "postgresql","mariadb","sqlserver","hive" -> {
                DatabaseMetaData md = DbSession.optional(db.conn::getMetaData,null);
                if (md != null) filterVersion(kinds,DbSession.optional(md::getDatabaseMajorVersion,0),
                    DbSession.optional(md::getDatabaseMinorVersion,-1));
                if (engine.equals("postgresql")) Postgres.filterCatalogs(db,kinds);
            }
            case "mysql","tidb","starrocks","clickhouse" -> {
                // TiDB and StarRocks may report a MySQL compatibility version over JDBC.
                // Use the vendor release already resolved during connection.
                Matcher parts = VERSION.matcher(version);
                if (parts.find()) {
                    int major = Integer.parseInt(parts.group(1)), minor = Integer.parseInt(parts.group(2));
                    filterVersion(kinds,major,minor);
                    if (engine.equals("mysql") && major == 5 && minor == 1 &&
                            parts.group(3) != null && Integer.parseInt(parts.group(3)) < 6) kinds.remove("EVENT");
                }
            }
        }
        return kinds;
    }

    void filterVersion(Set<String> kinds, int major, int minor) {
        if (major <= 0) return;
        switch (engine) {
            case "postgresql" -> {
                if (major < 11) kinds.remove("PROCEDURE");
                if (major < 9 || (major == 9 && minor >= 0 && minor < 3)) kinds.remove("MATERIALIZED VIEW");
                if (major < 9 || (major == 9 && minor == 0)) kinds.remove("FOREIGN TABLE");
                if (major < 9 || (major == 9 && minor == 0)) kinds.remove("EXTENSION");
            }
            case "mariadb" -> {
                if (major < 10 || (major == 10 && minor >= 0 && minor < 3)) kinds.remove("SEQUENCE");
            }
            case "mysql" -> { if (major < 5 || (major == 5 && minor == 0)) kinds.remove("EVENT"); }
            case "tidb" -> { if (major < 4) kinds.remove("SEQUENCE"); }
            case "starrocks" -> { if (major < 3) kinds.remove("ROLE"); }
            case "clickhouse" -> {
                if (major < 21 || (major == 21 && minor >= 0 && minor < 10)) kinds.remove("FUNCTION");
            }
            case "sqlserver" -> { if (major < 11) kinds.remove("SEQUENCE"); }
            case "hive" -> { if (major < 3) kinds.remove("MATERIALIZED VIEW"); }
        }
    }

    // JDBC getTables may also expose indexes, sequences and synonyms. Apply
    // this classification even for completion lookups without a type filter.
    String relationKind(String type, Set<String> kinds) {
        String kind = Objects.toString(type,"TABLE").toUpperCase(Locale.ROOT);
        if (kind.equals("FOREIGN TABLE") && kinds.contains(kind)) return kind;
        if (kind.equals("MATERIALIZED VIEW")) return kind;
        if (kind.equals("VIEW") || kind.endsWith(" VIEW")) return "VIEW";
        if (kind.equals("TABLE") || kind.endsWith(" TABLE") || kind.equals("GLOBAL TEMPORARY")
                || kind.equals("LOCAL TEMPORARY") || kind.equals("SYSTEM VERSIONED")) return "TABLE";
        return "";
    }

    // Only extra, non-relation sources. Listing an object does not imply
    // that JDBC can supply a runnable definition for it.
    Set<String> definitionKinds() {
        return switch (engine) {
            case "oracle", "dm" -> Set.of("FUNCTION","PROCEDURE","TRIGGER","INDEX","SEQUENCE","PACKAGE","PACKAGE BODY","TYPE","SYNONYM");
            case "postgresql" -> Set.of("FUNCTION","PROCEDURE","TRIGGER","INDEX","TYPE","EXTENSION");
            case "opengauss","gaussdb","vastbase","kingbase" -> Set.of("FUNCTION","PROCEDURE","TRIGGER","INDEX");
            case "mysql","oceanbase" -> Set.of("FUNCTION","PROCEDURE","TRIGGER","EVENT","INDEX");
            case "mariadb" -> Set.of("FUNCTION","PROCEDURE","TRIGGER","EVENT","SEQUENCE","INDEX");
            case "tidb" -> Set.of("SEQUENCE");
            case "db2" -> Set.of("FUNCTION","PROCEDURE","TRIGGER");
            case "sqlserver" -> Set.of("FUNCTION","PROCEDURE","TRIGGER","INDEX");
            case "sqlite" -> Set.of("TRIGGER","INDEX");
            case "duckdb" -> Set.of("FUNCTION","SEQUENCE","INDEX");
            case "clickhouse" -> Set.of("FUNCTION");
            default -> Set.of();
        };
    }

    void check(Metadata m) throws SQLException {
        String action = m.req.action, kind = m.req.objectType;
        if (action.equals("objects") || (action.equals("tables") && !kind.isEmpty())) {
            boolean relation = !relationKind(kind,m.db.objectKinds).isEmpty();
            if (!m.db.objectKinds.contains(kind) || relation != action.equals("tables"))
                throw ObjectCatalog.unsupported();
        }
        if (engine.equals("postgresql")) Postgres.checkContext(m);
    }
}
