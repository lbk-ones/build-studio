import java.nio.charset.StandardCharsets;
import java.sql.*;
import java.util.*;
import java.util.regex.*;
import static java.sql.DatabaseMetaData.*;

// JDBC metadata is the common path. SQL adapters cover engines whose drivers
// expose an incomplete DatabaseMetaData, or where a JDBC catalog means a
// different object than the database shown in the navigator.
final class Metadata {
    final DbSession db;
    final Operation op;
    final Request req;
    final Reply out = new Reply();
    final String catalog, schema;
    private int skipped;
    private int budget = Wire.JSON_BUDGET;
    private boolean commentsOmitted;

    Metadata(DbSession db, Operation op, Request req) {
        this.db = db;
        this.op = op;
        this.req = req;
        catalog = req.catalog.isEmpty() ? db.catalog : req.catalog;
        // A schema selected in the default catalog need not exist in a
        // different connector. Never silently browse that namesake there.
        boolean otherCatalog = (db.engine.equals("trino") || db.engine.equals("duckdb") || db.engine.equals("sqlserver"))
            && !catalog.equals(db.catalog);
        schema = !req.schema.isEmpty() ? req.schema : otherCatalog ? "" : db.schema;
    }

    Reply execute() throws Exception {
        MetadataAdapter adapter = db.metadata;
        adapter.check(this);
        switch (req.action) {
            case "catalogs": adapter.catalogs().load(this); break;
            case "schemas": adapter.schemas().load(this); break;
            case "tables": adapter.tables().load(this); pageComments(); break;
            case "objects": new ObjectCatalog(this).load(adapter.objects()); pageComments(); break;
            case "describe": describe(); break;
            case "ddl": return new Definition(this).load();
            default: throw new SQLException("未知元数据操作");
        }
        return out;
    }

    @FunctionalInterface interface Each { boolean accept(ResultSet row) throws SQLException; }

    void select(String sql, Each each, String... params) throws SQLException {
        boolean bind = params.length != 0;
        try (Statement stmt = bind ? db.conn.prepareStatement(sql) : db.conn.createStatement()) {
            op.watch(stmt);
            if (bind) {
                for (int i=0; i<params.length; i++) ((PreparedStatement)stmt).setString(i+1,params[i]);
            }
            try (ResultSet rs = bind ? ((PreparedStatement)stmt).executeQuery() : stmt.executeQuery(sql)) {
                eachRow(rs,each);
            }
        }
    }

    void eachRow(ResultSet rs, Each each) throws SQLException {
        while (rs.next()) {
            op.check();
            if (!each.accept(rs)) break;
        }
    }

    String scalar(String sql, int column, String... params) throws SQLException {
        String[] result = new String[1];
        select(sql, rs -> {
            result[0] = rs.getString(column);
            return false;
        },params);
        return result[0];
    }

    boolean add(String cat, String owner, String name, String type, String comment) throws SQLException {
        return add(new DbObject(cat,owner,name,type,comment));
    }

    boolean add(DbObject item) throws SQLException {
        String name = item.name(), type = item.type();
        if (name == null || name.isEmpty()) return true;
        if (req.action.equals("tables")) {
            if (!req.table.isEmpty() && !name.equalsIgnoreCase(req.table)) return true;
            String relation = db.metadata.relationKind(type,db.objectKinds);
            if (!db.objectKinds.contains(relation) || (!req.objectType.isEmpty() && !relation.equals(req.objectType)))
                return true;
        }
        if (!req.search.isEmpty() && !name.toLowerCase(Locale.ROOT).contains(req.search)) return true;
        if (skipped < req.offset) { skipped++; return true; }
        return addPageItem(item);
    }

    // SQL adapters that already applied a search and an offset on the
    // server still have to respect the byte and item limits of the frame.
    boolean addPageItem(DbObject item) throws SQLException {
        int bytes = item.jsonBytes();
        if (db.hasCatalogParent()) bytes += 13; // May become MATERIALIZED VIEW.
        if (out.objects.size() >= req.limit || bytes > budget) {
            if (out.objects.isEmpty()) throw new SQLException("对象信息超过单页限制");
            out.more = true;
            return false;
        }
        budget -= bytes;
        out.objects.add(item);
        return true;
    }

    boolean addCatalog(String name) throws SQLException {
        return add(name,"",name,"CATALOG","");
    }

    void analyticCatalogs() throws SQLException {
        // Doris prepends CatalogId. StarRocks starts with the catalog name.
        int column = db.engine.equals("doris") ? 2 : 1;
        select("SHOW CATALOGS", row -> {
            String name = row.getString(column);
            return add("",name,name,"CATALOG","");
        });
    }

    void analyticDatabases() throws SQLException {
        select("SHOW DATABASES" + (schema.isEmpty() ? "" : " FROM " + db.quote(schema)), row -> {
            String name = row.getString(1);
            return add(name,schema,name,"DATABASE","");
        });
    }

    // JDBC imported keys, SHOW FUNCTIONS and the optional enrichment queries
    // have no catalog argument. Never attach internal objects to a namesake.
    boolean localMetadata() {
        if (!db.hasCatalogParent()) return true;
        String internal = db.engine.equals("doris") ? "internal" : "default_catalog";
        return schema.equals(db.schema) && (schema.isEmpty() || schema.equals(internal));
    }

    void jdbcCatalogs() throws SQLException {
        try (ResultSet rs = db.conn.getMetaData().getCatalogs()) {
            eachRow(rs,row -> addCatalog(row.getString(1)));
        }
    }

    void sqlServerSchemas() throws SQLException {
        if (catalog.isEmpty()) jdbcSchemas();
        else select("SELECT name FROM " + db.quote(catalog) + ".sys.schemas ORDER BY name",
            rs -> add(catalog,rs.getString(1),rs.getString(1),"SCHEMA",""));
    }

    void jdbcSchemas() throws SQLException {
        jdbcSchemas(false);
    }

    void jdbcSchemas(boolean includeCurrent) throws SQLException {
        boolean generic = db.engine.equals("generic");
        try (ResultSet rs = db.conn.getMetaData().getSchemas()) {
            if (rs == null) throw new SQLFeatureNotSupportedException();
            if (includeCurrent && !schema.isEmpty() && !add(catalog,schema,schema,"SCHEMA","")) return;
            eachRow(rs, row -> {
                // Generic connections qualify objects with schema.table in
                // their current catalog. Do not show other catalogs' schemas.
                if (generic && !catalog.isEmpty()) {
                    String cat = DbSession.optional(() -> row.getString("TABLE_CATALOG"),"");
                    if (!cat.isEmpty() && !cat.equals(catalog)) return true;
                }
                String name = row.getString(1);
                if (includeCurrent && sameIdentifier(schema,name)) return true;
                return add(catalog,name,name,"SCHEMA","");
            });
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError unavailable) {
            if (!generic) throw unavailable;
            op.check();
            if (!schema.isEmpty() && out.objects.isEmpty()) add(catalog,schema,schema,"SCHEMA","");
        }
    }

    String jdbcCatalog() {
        return (db.engine.equals("generic") || db.engine.equals("sqlserver") || db.engine.equals("gbase")
                || db.engine.equals("duckdb") || db.engine.equals("trino") || db.mysql) && !catalog.isEmpty()
            ? catalog : null;
    }

    String pattern(String value) {
        if (value.isEmpty()) return null;
        String escape = DbSession.optional(() -> db.conn.getMetaData().getSearchStringEscape(),"");
        if (escape.isEmpty()) return value;
        return value.replace(escape,escape+escape).replace("_",escape+"_").replace("%",escape+"%");
    }

    private boolean sameIdentifier(String a, String b) {
        return db.engine.equals("iris") ? a.equalsIgnoreCase(b) : a.equals(b);
    }

    // Some drivers treat catalog arguments as hints. Don't re-label a row
    // from a different catalog with the requested catalog.
    private boolean matchesCatalog(ResultSet row, String requested) {
        if (requested == null || db.mysql) return true;
        String actual = DbSession.optional(() -> row.getString("TABLE_CAT"),"");
        return actual.isEmpty() || sameIdentifier(requested,actual);
    }

    void sqliteTables() throws SQLException {
        select("SELECT name, upper(type) FROM " + db.quote(catalog)
            + ".sqlite_schema WHERE type IN ('table','view') AND name NOT LIKE 'sqlite\\_%' ESCAPE '\\' ORDER BY name",
            rs -> add(catalog,"",rs.getString(1),rs.getString(2),""));
    }

    void mysqlTables() throws SQLException {
        String parent = db.hasCatalogParent() ? schema : "";
        if (!parent.isEmpty() && req.catalog.isEmpty() && !parent.equals(db.schema))
            throw new SQLException("请先选择该 Catalog 下的数据库");
        String source = catalog.isEmpty() ? "" : " FROM " +
            (parent.isEmpty() ? "" : db.quote(parent) + ".") + db.quote(catalog);
        boolean analytical = db.hasCatalogParent() && localMetadata();
        Set<String> materialized = analytical && !req.objectType.isEmpty() ? materializedViews("") : Set.of();
        try {
            select("SHOW FULL TABLES" + source, rs -> {
                String kind = rs.getMetaData().getColumnCount() >= 2 ? rs.getString(2) : "TABLE";
                if (materialized.contains(rs.getString(1))) kind = "MATERIALIZED VIEW";
                return add(catalog,parent,rs.getString(1),"BASE TABLE".equalsIgnoreCase(kind) ? "TABLE" : kind,"");
            });
        } catch (SQLException failed) {
            // SHOW TABLES loses the object kind. In a view directory that
            // would turn a failed request into a successful empty page.
            if (db.transaction || !out.objects.isEmpty() || req.objectType.endsWith("VIEW")) throw failed;
            op.check();
            select("SHOW TABLES" + source, rs -> add(catalog,parent,rs.getString(1),"TABLE",""));
        }
        if (analytical && req.objectType.isEmpty()) analyticMaterializedViews();
    }

    void clickhouseTables() throws SQLException {
        select("SELECT name, engine, comment FROM system.tables WHERE database = ? ORDER BY name",
            rs -> add(catalog,"",rs.getString(1),"MaterializedView".equals(rs.getString(2)) ? "MATERIALIZED VIEW"
                : rs.getString(2).endsWith("View") ? "VIEW" : "TABLE",
                rs.getString(3)),catalog);
    }

    void jdbcTables() throws SQLException {
        DatabaseMetaData md = db.conn.getMetaData();
        // A generic driver can also list indexes, sequences and system
        // objects here. Only offer relations that can be browsed as tables.
        String[] types = null;
        if (db.engine.equals("generic")) types = switch (req.objectType) {
            case "TABLE" -> new String[]{"TABLE","BASE TABLE"};
            case "VIEW" -> new String[]{"VIEW"};
            default -> new String[]{"TABLE","BASE TABLE","VIEW"};
        };
        String cat = jdbcCatalog();
        try (ResultSet rs = md.getTables(cat,pattern(schema),"%",types)) {
            eachRow(rs,row -> {
                if (!matchesCatalog(row,cat)) return true;
                String owner = row.getString("TABLE_SCHEM");
                if (!schema.isEmpty() && owner != null && !sameIdentifier(schema,owner)) return true;
                String type = row.getString("TABLE_TYPE");
                if (type == null) type = "TABLE";
                if (type.equals("BASE TABLE")) type = "TABLE";
                return add(catalog,owner,row.getString("TABLE_NAME"),type,row.getString("REMARKS"));
            });
        }
    }

    // SHOW FULL TABLES has no remarks, and SQL Server's JDBC remarks omit
    // MS_Description. Enrich only the visible page, after filtering and
    // pagination, without changing its size or looking up each row separately.
    private void pageComments() throws SQLException {
        boolean mssql = db.engine.equals("sqlserver");
        boolean mysql = db.mysql && !db.flight && req.action.equals("tables") && localMetadata();
        if ((!mysql && !mssql) || out.objects.isEmpty()) return;
        String owner = mssql ? schema : catalog;
        if (owner.isEmpty()) return;
        List<String> args = new ArrayList<>();
        args.add(owner);
        for (DbObject item : out.objects) {
            if (mssql ? owner.equals(item.schema()) : !item.type().contains("VIEW"))
                args.add(item.name());
        }
        if (args.size() == 1) return;
        String sql = mssql ? sqlServerDescriptions(false) :
            "SELECT table_name,table_comment FROM information_schema.tables WHERE table_schema=? AND table_name";
        sql += " IN (" + String.join(",",Collections.nCopies(args.size()-1,"?")) + ")";
        Map<String,String> comments = comments(sql,args.toArray(String[]::new));
        for (int i=0; i<out.objects.size(); i++) {
            DbObject item = out.objects.get(i);
            if (mssql && !owner.equals(item.schema())) continue;
            String text = comments.get(item.name());
            if (fitsComment(item.comment(),text))
                out.objects.set(i,new DbObject(item.catalog(),item.schema(),item.name(),item.type(),text,
                    item.ownerTable(),item.specificName()));
        }
    }

    private String sqlServerDescriptions(boolean columns) throws SQLException {
        String sys = catalog.isEmpty() ? "sys." : db.quote(catalog)+".sys.";
        return "SELECT " + (columns ? "c" : "o") + ".name,CAST(ep.value AS nvarchar(4000)) FROM " +
            sys+"objects o JOIN "+sys+"schemas s ON s.schema_id=o.schema_id JOIN "+
            sys+"extended_properties ep ON ep.class=1 AND ep.major_id=o.object_id AND ep.name=N'MS_Description' " +
            (columns ? "JOIN "+sys+"columns c ON c.object_id=o.object_id AND c.column_id=ep.minor_id " :
                "AND ep.minor_id=0 ") + "WHERE s.name=? AND o.name";
    }

    private Map<String,String> comments(String sql, String... args) throws SQLException {
        Map<String,String> comments = new HashMap<>();
        try {
            select(sql,row -> { comments.put(row.getString(1),row.getString(2)); return true; },args);
        } catch (SQLException | UnsupportedOperationException unavailable) {
            // A restricted catalog must not hide otherwise accessible objects.
            op.check();
            return Map.of();
        }
        return comments;
    }

    private boolean fitsComment(String previous, String text) {
        if (text == null || text.isBlank()) return false;
        int extra = Wire.jsonBytes(text) - Wire.jsonBytes(previous);
        if (extra > budget) return false;
        budget -= extra;
        return true;
    }

    // SHOW FULL TABLES reports asynchronous materialized views as BASE TABLE
    // on Doris 4.1 and VIEW on StarRocks 4.2. Resolve just this page in one query.
    // Flight SQL has no JDBC bind slots. Only use a plain literal for the
    // required TVF argument, and encode arbitrary object names as hex.
    private void analyticMaterializedViews() throws SQLException {
        StringJoiner names = new StringJoiner(",");
        boolean doris = db.engine.equals("doris");
        for (DbObject obj : out.objects) {
            if ((doris ? "TABLE" : "VIEW").equalsIgnoreCase(obj.type()))
                names.add("UNHEX('" + HexFormat.of().formatHex(obj.name().getBytes(StandardCharsets.UTF_8)) + "')");
        }
        if (names.length() == 0) return;
        Set<String> views = materializedViews(" IN (" + names + ")");
        if (!views.isEmpty()) out.objects.replaceAll(o -> views.contains(o.name())
            ? new DbObject(o.catalog(),o.schema(),o.name(),"MATERIALIZED VIEW",o.comment()) : o);
    }

    private Set<String> materializedViews(String filter) throws SQLException {
        if (catalog == null || catalog.isBlank() || catalog.length() > 1024
                || catalog.indexOf('\'') >= 0 || catalog.indexOf('\\') >= 0
                || catalog.chars().anyMatch(Character::isISOControl)) return Set.of();
        boolean doris = db.engine.equals("doris");
        Set<String> views = new HashSet<>();
        try {
            String query = doris ? "SELECT Name FROM mv_infos('database'='" + catalog + "')" + (filter.isEmpty() ? "" : " WHERE Name")
                : "SELECT TABLE_NAME FROM information_schema.materialized_views WHERE TABLE_SCHEMA='" + catalog + "'" + (filter.isEmpty() ? "" : " AND TABLE_NAME");
            select(query + filter, rs -> { views.add(rs.getString(1)); return true; });
        } catch (SQLException unavailable) {
            // Older servers, external catalogs and restricted accounts may
            // lack these metadata sources. Retain the SHOW FULL TABLES result.
            op.check();
            if (req.objectType.equals("MATERIALIZED VIEW")) throw unavailable;
            return Set.of();
        }
        return views;
    }

    // Comments are optional for a data grid, unlike column names, defaults,
    // key and identity flags. Never silently shorten a reconstructed DDL.
    private void omitColumnComments() {
        if (commentsOmitted || !req.action.equals("describe")) return;
        commentsOmitted = true;
        for (Column col : out.columns) {
            budget += Wire.jsonBytes(col.comment) - Wire.jsonBytes(null);
            col.comment = null;
        }
    }

    void addColumn(Column col) throws SQLException {
        normalizeCharacterType(col);
        if (commentsOmitted) col.comment = null;
        int bytes = col.jsonBytes();
        if (bytes > budget && !commentsOmitted) {
            omitColumnComments();
            if (commentsOmitted) {
                col.comment = null;
                bytes = col.jsonBytes();
            }
        }
        budget -= bytes;
        if (budget < 0 || out.columns.size() >= Wire.MAX_COLUMNS)
            throw new SQLException("表字段信息过大，请按列查询元数据");
        out.columns.add(col);
    }

    void describe() throws SQLException {
        if (req.table.isEmpty()) throw new SQLException("缺少表名");
        db.metadata.columns().load(this);
        if (out.columns.isEmpty()) throw new SQLException("未找到该对象的字段，请检查库名、模式和权限");
        if (req.action.equals("describe") && req.objectType.toUpperCase(Locale.ROOT).contains("VIEW")) {
            try {
                db.metadata.viewDependencies().load(this);
            } catch (SQLException unavailable) {
                op.check();
                out.dependencies.clear();
                out.message = "未能读取视图依赖，请核对原生 DDL";
            }
        } else importedKeys();
        if (commentsOmitted) {
            String note = "元数据超过传输限制，已省略全部字段注释，请查阅原生 DDL";
            out.message = out.message == null ? note : out.message + "。" + note;
        }
    }

    boolean addDependency(DbObject target) {
        int bytes = target.jsonBytes();
        if (out.dependencies.size() >= 2000 || bytes > budget) {
            out.message = "视图依赖超过传输限制，仅列出部分对象";
            return false;
        }
        budget -= bytes;
        out.dependencies.add(target);
        return true;
    }

    void importedKeys() throws SQLException {
        if (localMetadata() && !req.objectType.toUpperCase(Locale.ROOT).contains("VIEW")
                && !db.engine.equals("clickhouse") && !db.engine.equals("hive") && !db.flight) {
            try {
                // Optional JDBC metadata must not discard the columns and
                // indexes of a driver with no imported-key implementation.
                out.foreignKeys.addAll(new ForeignKeys(this,budget).load());
            } catch (SQLException | UnsupportedOperationException | AbstractMethodError unsupported) {
                op.check();
                String note = "未能获取完整外键信息，请核对原生 DDL";
                out.message = out.message == null ? note : out.message + "。" + note;
            }
        }
    }

    void jdbcColumns() throws SQLException {
        DatabaseMetaData md = db.conn.getMetaData();
        String cat = jdbcCatalog();
        String owner = db.mysql || schema.isEmpty() ? null : schema;
        try (ResultSet rs = md.getColumns(cat,owner == null ? null : pattern(owner),pattern(req.table),"%")) {
            eachRow(rs,row -> {
                if (!matchesCatalog(row,cat) || !sameIdentifier(req.table,row.getString("TABLE_NAME"))) return true;
                String name = row.getString("TABLE_SCHEM");
                if (owner != null && name != null && !sameIdentifier(owner,name)) return true;
                Column c = new Column();
                c.name = row.getString("COLUMN_NAME");
                c.type = row.getString("TYPE_NAME");
                c.size = row.getInt("COLUMN_SIZE");
                c.jdbcType = row.getInt("DATA_TYPE");
                c.nullable = row.getInt("NULLABLE") != columnNoNulls;
                c.defaultValue = row.getString("COLUMN_DEF");
                c.comment = row.getString("REMARKS");
                c.autoIncrement = "YES".equalsIgnoreCase(DbSession.optional(() -> row.getString("IS_AUTOINCREMENT"),""));
                c.generated = "YES".equalsIgnoreCase(DbSession.optional(() -> row.getString("IS_GENERATEDCOLUMN"),""));
                // GaussDB and openGauss B drivers can report AUTO_INCREMENT
                // as COLUMN_DEF while leaving IS_AUTOINCREMENT unset.
                if ((db.engine.equals("opengauss") || db.engine.equals("gaussdb")) && db.compatibility.equals("B")
                        && "AUTO_INCREMENT".equalsIgnoreCase(c.defaultValue)) {
                    c.autoIncrement = true;
                    c.defaultValue = null;
                }
                // DM8 reports old vendor type numbers here, but uses the
                // standard JDBC 4.2 names and numbers in ResultSetMetaData.
                // Keep grid edits and imports on the same offset-aware path.
                if (db.engine.equals("dm")) {
                    if ("DATETIME WITH TIME ZONE".equalsIgnoreCase(c.type)) {
                        c.type = "TIMESTAMP WITH TIME ZONE";
                        c.jdbcType = Types.TIMESTAMP_WITH_TIMEZONE;
                    } else if ("TIME WITH TIME ZONE".equalsIgnoreCase(c.type)) {
                        c.jdbcType = Types.TIME_WITH_TIMEZONE;
                    }
                }
                if (c.supportsScale()) {
                    int scale = row.getInt("DECIMAL_DIGITS");
                    if (!DbSession.optional(row::wasNull,true)) c.scale = scale;
                }
                if (db.engine.equals("sqlserver") && c.type!=null) {
                    if (c.type.toUpperCase(Locale.ROOT).endsWith(" IDENTITY")) {
                        c.type = c.type.substring(0,c.type.length()-9);
                        c.autoIncrement = true;
                    }
                    if ("timestamp".equalsIgnoreCase(c.type) || "rowversion".equalsIgnoreCase(c.type))
                        c.generated = true;
                }
                addColumn(c);
                return true;
            });
        }
        if (db.engine.equals("postgresql") && !out.columns.isEmpty())
            Postgres.enrich(this);
        if (db.engine.equals("oracle") && owner!=null && !out.columns.isEmpty())
            oracleDetails(owner);
        if (db.engine.equals("oceanbase") && !out.columns.isEmpty()) {
            // OceanBase Connector/J 2.4 omits UNSIGNED in getColumns(). A
            // signed BIGINT binder would reject the upper half of its range.
            // Enrich the JDBC metadata in one lookup, not one per column.
            Map<String,Column> columns = new HashMap<>();
            for (Column c : out.columns) columns.put(c.name, c);
            try {
                select("SHOW FULL COLUMNS FROM " + db.qualified(req), row -> {
                    Column c = columns.get(row.getString("Field"));
                    if (c == null) return true;
                    String type = SqlText.baseType(row.getString("Type"));
                    if (type.endsWith(" UNSIGNED") && type.length() <= 32) c.type = type;
                    String extra = Objects.toString(row.getString("Extra"), "").toLowerCase(Locale.ROOT);
                    c.generated |= extra.contains("stored generated") || extra.contains("virtual generated");
                    c.autoIncrement |= extra.contains("auto_increment");
                    return true;
                });
            } catch (SQLException | UnsupportedOperationException unsupported) {
                op.check();
                out.message = "当前驱动未能核对无符号类型与生成列，请检查原生 DDL";
            }
        }
        if ((db.engine.equals("opengauss") || db.engine.equals("gaussdb")) && owner != null
                && out.columns.stream().anyMatch(c -> !c.generated && c.defaultValue != null)) {
            // openGauss JDBC 6/7 and GaussDB 506 expose stored expressions as
            // COLUMN_DEF and omit IS_GENERATEDCOLUMN. One lookup for the table
            // avoids classifying ordinary expression defaults as generated.
            // GaussDB 507 also reports both kinds of IDENTITY as NEVER in
            // information_schema. Only ALWAYS forbids explicit inserts.
            String generatedSQL = db.engine.equals("gaussdb")
                ? "SELECT a.attname FROM pg_catalog.pg_class c "
                    + "JOIN pg_catalog.pg_namespace n ON n.oid=c.relnamespace "
                    + "JOIN pg_catalog.pg_attribute a ON a.attrelid=c.oid "
                    + "LEFT JOIN pg_catalog.pg_attrdef d ON d.adrelid=c.oid AND d.adnum=a.attnum "
                    + "WHERE n.nspname=? AND c.relname=? AND a.attnum>0 AND NOT a.attisdropped "
                    + "AND (a.attidentity='a' OR d.adgencol='s')"
                : "SELECT column_name FROM information_schema.columns "
                    + "WHERE table_schema=? AND table_name=? AND is_generated='ALWAYS'";
            Set<String> generated = new HashSet<>();
            select(generatedSQL,row -> { generated.add(row.getString(1)); return true; },owner,req.table);
            for (Column c : out.columns) {
                if (generated.contains(c.name)) {
                    c.generated = true;
                    c.defaultValue = null;
                }
            }
        }
        Map<String,Integer> keys = new HashMap<>();
        try (ResultSet rs = md.getPrimaryKeys(cat,owner,req.table)) {
            if (rs == null) throw new SQLFeatureNotSupportedException();
            eachRow(rs,row -> {
                keys.put(row.getString("COLUMN_NAME"),DbSession.optional(() -> row.getInt("KEY_SEQ"),0));
                return true;
            });
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError ignored) {
            keys.clear();
            out.message = "驱动不提供主键信息";
        }
        for (Column c : out.columns) {
            c.primaryKey = keys.containsKey(c.name);
            c.keyPosition = keys.getOrDefault(c.name,0);
        }
        if (db.engine.equals("tidb") && keys.size() == 1 && out.columns.stream().anyMatch(c ->
                c.primaryKey && !c.autoIncrement && c.jdbcType == Types.BIGINT)) {
            // Connector/J and SHOW FULL COLUMNS omit AUTO_RANDOM. TiDB
            // identifies it independently of AUTO_INCREMENT in NEXT_ROW_ID.
            try {
                select("SHOW TABLE " + db.qualified(req) + " NEXT_ROW_ID", row -> {
                    if ("AUTO_RANDOM".equalsIgnoreCase(row.getString("ID_TYPE"))) {
                        String key = row.getString("COLUMN_NAME");
                        for (Column c : out.columns) {
                            if (c.primaryKey && c.name.equals(key)) {
                                c.generated = true;
                                c.autoIncrement = true;
                            }
                        }
                    }
                    return true;
                });
            } catch (SQLException unsupported) {
                op.check();
                out.message = "无法核对 TiDB AUTO_RANDOM 属性，请在新增或导入前查看原生 DDL";
            }
        }
        Map<String,DbIndex> indexes = new LinkedHashMap<>();
        if (db.engine.equals("duckdb")) {
            DuckDB.indexes(this,indexes);
            out.indexes.addAll(indexes.values());
            return;
        }
        if (db.engine.equals("trino")) return;
        try (ResultSet rs = md.getIndexInfo(cat,owner,req.table,false,true)) {
            if (rs == null) throw new SQLFeatureNotSupportedException();
            eachRow(rs,row -> {
                String name = row.getString("INDEX_NAME");
                String column = row.getString("COLUMN_NAME");
                if (name == null || column == null) return true;
                addIndex(indexes,name,!row.getBoolean("NON_UNIQUE"),column);
                return true;
            });
        } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError ignored) {
            out.message = "驱动不提供索引信息";
        }
        out.indexes.addAll(indexes.values());
        if (db.engine.equals("sqlserver") && owner != null && !out.columns.isEmpty() && !commentsOmitted) {
            Map<String,String> descriptions = comments(sqlServerDescriptions(true)+"=?",owner,req.table);
            for (Column c : out.columns) {
                String text = descriptions.get(c.name);
                if (fitsComment(c.comment,text)) c.comment = text;
                else if (text != null && !text.isBlank() && req.action.equals("describe")) {
                    omitColumnComments();
                    break;
                }
            }
        }
    }

    // Older ojdbc11 drivers expose identity columns as a sequence default,
    // and ordinary JDBC metadata omits comments unless remarksReporting is
    // enabled for the whole connection. Resolve just the requested table.
    private void oracleDetails(String owner) throws SQLException {
        Map<String,Column> columns = new HashMap<>();
        for (Column c : out.columns) columns.put(c.name,c);
        boolean identity = db.conn.getMetaData().getDatabaseMajorVersion()>=12;
        String query = identity ? """
            SELECT c.COLUMN_NAME,c.COMMENTS,i.GENERATION_TYPE
              FROM ALL_COL_COMMENTS c LEFT JOIN ALL_TAB_IDENTITY_COLS i
                ON i.OWNER=c.OWNER AND i.TABLE_NAME=c.TABLE_NAME AND i.COLUMN_NAME=c.COLUMN_NAME
             WHERE c.OWNER=? AND c.TABLE_NAME=? AND (c.COMMENTS IS NOT NULL OR i.COLUMN_NAME IS NOT NULL)
            """ : "SELECT COLUMN_NAME,COMMENTS,NULL FROM ALL_COL_COMMENTS WHERE OWNER=? AND TABLE_NAME=? AND COMMENTS IS NOT NULL";
        select(query,rs -> {
            Column c = columns.get(rs.getString(1));
            if (c==null) return true;
            String comment = rs.getString(2);
            String generation = rs.getString(3);
            if (generation!=null) {
                c.autoIncrement=true;
                c.generated="ALWAYS".equalsIgnoreCase(generation);
                c.defaultValue=null;
            }
            if (comment!=null && !commentsOmitted) {
                int extra = Wire.jsonBytes(comment) - Wire.jsonBytes(c.comment);
                if (extra > budget) omitColumnComments();
                if (!commentsOmitted) {
                    if (extra > budget) throw new SQLException("表字段注释超出传输限制");
                    budget -= extra;
                    c.comment=comment;
                }
            }
            return true;
        },owner,req.table);
    }

    void addIndex(Map<String,DbIndex> indexes, String name, boolean unique, String column) throws SQLException {
        DbIndex idx = indexes.computeIfAbsent(name,k -> new DbIndex(k,unique,new ArrayList<>()));
        int bytes = 64 + Wire.jsonBytes(name) + Wire.jsonBytes(column);
        if (bytes > budget) omitColumnComments();
        budget -= bytes;
        if (budget < 0 || indexes.size() > Wire.MAX_COLUMNS || idx.columns().size() >= Wire.MAX_COLUMNS)
            throw new SQLException("索引信息过大");
        idx.columns().add(column);
    }

    void sqliteColumns() throws SQLException {
        String prefix = "PRAGMA " + db.quote(catalog) + ".";
        String table = "(" + db.quote(req.table) + ")";
        select(prefix + "table_xinfo" + table, rs -> {
            if (rs.getInt("hidden") == 1) return true;
            Column c = new Column();
            c.name = rs.getString("name");
            c.type = rs.getString("type");
            readType(c);
            c.keyPosition = rs.getInt("pk");
            c.primaryKey = c.keyPosition > 0;
            c.nullable = rs.getInt("notnull") == 0;
            c.defaultValue = rs.getString("dflt_value");
            c.generated = rs.getInt("hidden") >= 2;
            addColumn(c);
            return true;
        });
        List<Column> keys = out.columns.stream().filter(c -> c.primaryKey).toList();
        // Only a rowid alias receives an implicit value. WITHOUT ROWID and
        // INTEGER PRIMARY KEY DESC have a distinct PK index, even for one key.
        if (keys.size() == 1 && "INTEGER".equalsIgnoreCase(keys.get(0).type)) keys.get(0).autoIncrement = true;
        // Let SQLite expand both PRAGMAs in a single statement instead of one
        // round trip per index. Bind the catalog for attached databases too.
        Map<String,DbIndex> indexes = new LinkedHashMap<>();
        select("""
            SELECT il.name, il."unique", ic.name, il.origin
              FROM pragma_index_list(?, ?) il CROSS JOIN pragma_index_info(il.name, ?) ic
             WHERE ic.name IS NOT NULL ORDER BY il.seq, ic.seqno
            """, rs -> {
            if (keys.size() == 1 && "pk".equals(rs.getString(4))) keys.get(0).autoIncrement = false;
            addIndex(indexes,rs.getString(1),rs.getBoolean(2),rs.getString(3));
            return true;
        },req.table,catalog,catalog);
        if (keys.size() == 1 && keys.get(0).autoIncrement) keys.get(0).nullable = false;
        out.indexes.addAll(indexes.values());
    }

    // SHOW FULL COLUMNS on both servers can omit generated and identity
    // flags. Read their canonical SHOW CREATE column lines, stopping before
    // quoted literals so a default or a comment cannot set either flag.
    private static final Pattern ANALYTIC_COLUMN = Pattern.compile(
        "(?m)^[ \\t]*`((?:[^`\\r\\n]|``)++)`[ \\t]+([^'\"`\\r\\n]*)");
    private static final Pattern ANALYTIC_ATTRIBUTE = Pattern.compile(
        "(?i)\\s(AS|AUTO_INCREMENT)(?=[\\s(]|$)");

    private static Map<String,String> analyticAttributes(String ddl) {
        Map<String,String> attributes = new HashMap<>();
        Matcher column = ANALYTIC_COLUMN.matcher(ddl);
        while (column.find()) {
            Matcher attribute = ANALYTIC_ATTRIBUTE.matcher(column.group(2));
            if (attribute.find())
                attributes.put(column.group(1).replace("``","`"),attribute.group(1).toUpperCase(Locale.ROOT));
        }
        return attributes;
    }

    void analyticColumns() throws SQLException {
        String table = db.qualified(req);
        // OLAP sort keys are not necessarily unique. Do not offer edits based
        // on a DUPLICATE KEY or AGGREGATE KEY as if it were a primary key.
        String ddl = DbSession.optional(() -> scalar("SHOW CREATE TABLE " + table,2),"");
        boolean unique = Pattern.compile("(?im)^\\s*(PRIMARY|UNIQUE)\\s+KEY\\s*\\(").matcher(ddl).find();
        Map<String,String> attributes = req.objectType.toUpperCase(Locale.ROOT).contains("VIEW")
            ? Map.of() : analyticAttributes(ddl);
        Each column = rs -> {
            Column c = new Column();
            c.name = rs.getString("Field");
            c.type = rs.getString("Type");
            readType(c);
            c.nullable = !"NO".equalsIgnoreCase(rs.getString("Null"));
            String key = rs.getString("Key");
            c.primaryKey = "PRI".equalsIgnoreCase(key) || (unique && ("YES".equalsIgnoreCase(key) || "true".equalsIgnoreCase(key)));
            c.defaultValue = rs.getString("Default");
            c.comment = DbSession.optional(() -> rs.getString("Comment"),"");
            String extra = DbSession.optional(() -> rs.getString("Extra"),"").toLowerCase(Locale.ROOT);
            String attribute = attributes.get(c.name);
            c.autoIncrement = extra.contains("auto_increment") || "AUTO_INCREMENT".equals(attribute);
            c.generated = extra.contains("generated") && !extra.contains("default_generated") || "AS".equals(attribute);
            addColumn(c);
            return true;
        };
        try { select("SHOW FULL COLUMNS FROM " + table,column); }
        catch (SQLException e) {
            if (!out.columns.isEmpty() || db.transaction) throw e;
            op.check();
            select("DESC " + table,column);
        }
        Map<String,DbIndex> indexes = new LinkedHashMap<>();
        try {
            select("SHOW INDEX FROM " + table, rs -> {
                String name = rs.getString("Key_name"), field = rs.getString("Column_name");
                // Doris returns an empty Non_unique cell even for INVERTED
                // and BITMAP indexes. Neither index enforces uniqueness.
                if (name != null && field != null)
                    addIndex(indexes,name,!db.engine.equals("doris") && !rs.getBoolean("Non_unique"),field);
                return true;
            });
        } catch (SQLException unsupported) {
            op.check();
            out.message = "当前驱动未返回索引信息，可查看原生 DDL";
        }
        out.indexes.addAll(indexes.values());
    }

    void clickhouseColumns() throws SQLException {
        select("SELECT name, type, default_expression, comment, default_kind FROM system.columns "
                + "WHERE database = ? AND table = ? ORDER BY position", rs -> {
            Column c = new Column();
            c.name = rs.getString(1);
            c.type = rs.getString(2);
            readType(c);
            c.nullable = c.type.startsWith("Nullable(");
            c.defaultValue = rs.getString(3);
            c.comment = rs.getString(4);
            c.generated = Set.of("MATERIALIZED","ALIAS","EPHEMERAL").contains(rs.getString(5));
            addColumn(c);
            return true;
        },catalog,req.table);
    }

    private static final Pattern SIZE = Pattern.compile("\\(\\s*([0-9]{1,9})\\s*(?:,\\s*([0-9]{1,9})\\s*)?\\)");
    private static final Pattern CHARACTER = Pattern.compile(
        "(BPCHAR|CHAR|CHARACTER|NCHAR|NATIONAL CHAR(?:ACTER)?|N?VARCHAR|(?:NATIONAL )?CHAR(?:ACTER)? VARYING)" +
        "(?:\\s*\\(\\s*([0-9]{1,9})\\s*\\))?", Pattern.CASE_INSENSITIVE);

    // Some drivers (notably SQLite) return VARCHAR as the JDBC code for
    // a declared CHAR. Prefer a specific declaration. Never infer fixed
    // length from the width of a VARCHAR or from its current row values.
    static void normalizeCharacterType(Column col) {
        if (col.type == null || col.type.isBlank()) {
            col.type = switch (col.jdbcType) {
                case Types.CHAR -> "CHAR";
                case Types.NCHAR -> "NCHAR";
                case Types.VARCHAR -> "VARCHAR";
                case Types.NVARCHAR -> "NVARCHAR";
                default -> col.type;
            };
            return;
        }
        Matcher match = CHARACTER.matcher(col.type.strip());
        if (!match.matches()) return;
        String base = match.group(1).toUpperCase(Locale.ROOT);
        boolean national = base.startsWith("N");
        boolean varying = base.contains("VAR");
        col.jdbcType = national ? (varying ? Types.NVARCHAR : Types.NCHAR)
                                : (varying ? Types.VARCHAR : Types.CHAR);
        if (match.group(2) != null) col.size = Integer.parseInt(match.group(2));
        if (base.equals("BPCHAR") || base.contains("CHARACTER") || base.contains(" ")) {
            col.type = JDBCType.valueOf(col.jdbcType).getName();
        }
    }

    static void readType(Column col) {
        String base = col.type == null ? "" : SqlText.baseType(col.type);
        col.jdbcType = switch (base) {
            case "STRING","TEXT","VARCHAR2" -> Types.VARCHAR;
            case "INT","INT32","UINT32" -> Types.INTEGER;
            case "UINT64","INT64" -> Types.BIGINT;
            case "LARGEINT","INT128","UINT128","INT256","UINT256" -> Types.NUMERIC;
            case "INT16","UINT16" -> Types.SMALLINT;
            case "INT8","UINT8" -> Types.TINYINT;
            case "DATEV2","DATE32" -> Types.DATE;
            case "DATETIME","DATETIMEV2","DATETIME64","TIMESTAMP WITHOUT TIME ZONE" -> Types.TIMESTAMP;
            case "TIMESTAMP WITH TIME ZONE" -> Types.TIMESTAMP_WITH_TIMEZONE;
            case "TIME WITH TIME ZONE" -> Types.TIME_WITH_TIMEZONE;
            case "TIME WITHOUT TIME ZONE" -> Types.TIME;
            case "FLOAT32" -> Types.FLOAT;
            case "FLOAT64","DOUBLE PRECISION" -> Types.DOUBLE;
            case "DEC","FIXED","DECIMALV2","DECIMALV3" -> Types.DECIMAL;
            case "BOOL" -> Types.BOOLEAN;
            default -> {
                try { yield JDBCType.valueOf(base).getVendorTypeNumber(); }
                catch (IllegalArgumentException unknown) { yield Types.OTHER; }
            }
        };
        if (col.type == null || col.type.indexOf('(') < 0) return;
        switch (col.jdbcType) {
            case Types.CHAR, Types.NCHAR, Types.VARCHAR, Types.NVARCHAR, Types.BINARY, Types.VARBINARY, Types.DECIMAL, Types.NUMERIC -> {
                Matcher size = SIZE.matcher(col.type);
                if (size.find()) {
                    col.size = Integer.parseInt(size.group(1));
                    if (size.group(2) != null) col.scale = Integer.parseInt(size.group(2));
                }
            }
        }
    }
}
