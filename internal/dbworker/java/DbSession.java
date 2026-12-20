import java.io.*;
import java.nio.charset.StandardCharsets;
import java.nio.file.*;
import java.security.KeyStore;
import java.security.cert.*;
import java.sql.*;
import java.util.*;
import java.util.regex.*;

final class DbSession {
    Connection conn;
    String engine, password, catalog, schema;
    boolean transaction, readOnly, mysql, sqlite, flight;
    private final Map<String,Cursor> cursors = new HashMap<>();
    private static final Set<String> MYSQL = Set.of("mysql","mariadb","doris","starrocks","tidb","oceanbase");
    // Their JDBC adapters may emulate MySQL metadata, but setting autocommit
    // to false does not guarantee that ROLLBACK undoes even a single INSERT.
    private static final Set<String> NO_JDBC_TX = Set.of("doris","starrocks","clickhouse");
    private static final Set<String> POSTGRES = Set.of("opengauss","gaussdb","kingbase","vastbase","postgresql");
    static boolean isPg(String engine) { return POSTGRES.contains(engine); }
    boolean usesCatalog() { return mysql || sqlite || engine.equals("clickhouse"); }

    @FunctionalInterface interface Lookup<T> { T get() throws SQLException; }
    static <T> T optional(Lookup<T> lookup, T fallback) {
        try {
            T v = lookup.get();
            return v == null ? fallback : v;
        } catch (SQLException | UnsupportedOperationException | AbstractMethodError unsupported) {
            return fallback;
        }
    }

    Reply open(Wire data) throws Exception {
        engine = data.text();
        String className = data.text();
        String url = data.text();
        String database = data.text();
        String user = data.text();
        password = data.text();
        String trustedCertificate = data.text();
        readOnly = data.count(1) != 0;
        mysql = MYSQL.contains(engine);
        sqlite = engine.equals("sqlite");
        flight = engine.equals("doris") && className.startsWith("org.apache.arrow.");
        Properties props = new Properties();
        for (int i=data.count(128); i>0; i--) props.setProperty(data.text(),data.text());
        data.finish();
        if (!user.isEmpty()) props.setProperty("user",user);
        if (!password.isEmpty()) props.setProperty("password",password);
        if (!trustedCertificate.isEmpty()) configureTrust(trustedCertificate,props);
        if (className.equals("com.mysql.cj.jdbc.Driver") && engine.equals("mysql"))
            props.putIfAbsent("useCursorFetch","true");
        if (!flight && (engine.equals("doris") || engine.equals("starrocks")))
            props.putIfAbsent("rewriteBatchedStatements","true");
        DriverManager.setLoginTimeout(30);
        // Instantiate exactly the class the Agent resolved, even when multiple
        // classpath services implement the same JDBC URL scheme.
        Driver driver = Class.forName(className).asSubclass(Driver.class).getDeclaredConstructor().newInstance();
        conn = driver.connect(url,props);
        if (conn == null) throw new SQLException("所选 JDBC 驱动不支持此连接地址");
        if (flight && !database.isEmpty()) {
            try (Statement stmt = conn.createStatement()) { stmt.execute("USE " + quote(database)); }
        }
        if (readOnly) {
            if (sqlite) {
                try (Statement stmt = conn.createStatement()) { stmt.execute("PRAGMA query_only=ON"); }
            } else {
                optional(() -> { conn.setReadOnly(true); return true; },false);
            }
        }
        catalog = sqlite ? "main" : usesCatalog() ? database : "";
        schema = "";
        refreshContext();
        if (engine.equals("gbase") && catalog.isBlank()) catalog = database;
        Reply out = new Reply();
        out.product = optional(() -> conn.getMetaData().getDatabaseProductName(),engine);
        out.version = optional(() -> conn.getMetaData().getDatabaseProductVersion(),"");
        // These drivers may advertise the MySQL or PostgreSQL wire protocol
        // version instead of the database release that the user connected to.
        if (engine.equals("starrocks") || engine.equals("doris")) {
            out.product = engine.equals("doris") ? "Apache Doris" : "StarRocks";
            String build = optional(() -> {
                try (Statement stmt = conn.createStatement();
                     ResultSet rs = stmt.executeQuery("SHOW VARIABLES LIKE 'version_comment'")) {
                    return rs.next() ? rs.getString(2) : null;
                }
            },"");
            if (!build.isBlank()) out.version = build.replaceFirst("(?i)^doris version doris-", "");
        } else if (engine.equals("opengauss")) {
            out.product = "openGauss";
            String build = optional(() -> {
                try (Statement stmt = conn.createStatement(); ResultSet rs = stmt.executeQuery("SELECT version()")) {
                    return rs.next() ? rs.getString(1) : null;
                }
            },"");
            Matcher version = Pattern.compile("(?i)openGauss\\s+([^\\s)]+)").matcher(build);
            if (version.find()) out.version = version.group(1);
        }
        return withContext(out);
    }

    // JSSE state is scoped to this connection's JVM. The directory and store
    // disappear when the worker exits, including forced termination. TLS mode
    // and hostname verification remain controlled by the Agent's JDBC URL.
    private void configureTrust(String pem, Properties props) throws Exception {
        byte[] bytes = pem.getBytes(StandardCharsets.US_ASCII);
        CertificateFactory factory = CertificateFactory.getInstance("X.509");
        var chain = factory.generateCertificates(new ByteArrayInputStream(bytes));
        if (chain.size() != 1) throw new CertificateException("请提供一份受信任的 X.509 证书");
        X509Certificate trusted = (X509Certificate)chain.iterator().next();
        trusted.checkValidity();
        String secret = UUID.randomUUID().toString();
        KeyStore store = KeyStore.getInstance("JKS");
        store.load(null, null);
        store.setCertificateEntry("database",trusted);
        Path file = Files.createTempFile("jdbc-trust-", ".jks");
        try (OutputStream out = Files.newOutputStream(file)) { store.store(out,secret.toCharArray()); }
        System.setProperty("javax.net.ssl.trustStore",file.toString());
        System.setProperty("javax.net.ssl.trustStoreType",store.getType());
        System.setProperty("javax.net.ssl.trustStorePassword",secret);
        if (isPg(engine) || engine.equals("clickhouse")) {
            Path root = Files.createTempFile("jdbc-root-", ".pem");
            Files.write(root,bytes);
            props.setProperty("sslrootcert",root.toString());
        }
    }

    private void refreshContext() {
        if (sqlite) return;
        catalog = optional(conn::getCatalog,catalog);
        if (!usesCatalog()) schema = optional(conn::getSchema,schema);
        if (mysql || engine.equals("clickhouse")) {
            String sql = mysql ? "SELECT DATABASE()" : "SELECT currentDatabase()";
            catalog = optional(() -> {
                try (Statement s=conn.createStatement(); ResultSet rs=s.executeQuery(sql)) {
                    return rs.next() ? rs.getString(1) : null;
                }
            },catalog);
        }
        if (!usesCatalog() && schema.isEmpty() && Set.of("db2","oracle","dm","gbase").contains(engine))
            schema = optional(() -> conn.getMetaData().getUserName(),schema);
    }

    private Reply withContext(Reply out) {
        out.catalog = catalog;
        out.schema = schema;
        return out;
    }

    String quote(String identifier) throws SQLException {
        if (identifier == null || identifier.isEmpty() || identifier.indexOf(0) >= 0 || identifier.length() > 1024)
            throw new SQLException("对象名称无效");
        String mark = usesCatalog() ? Character.toString((char)96) : "\"";
        if (engine.equals("sqlserver")) return "[" + identifier.replace("]","]]") + "]";
        return mark + identifier.replace(mark, mark+mark) + mark;
    }

    String qualified(Request req) throws SQLException {
        return qualified(req.catalog,req.schema,req.table);
    }

    String qualified(String catalog, String schema, String table) throws SQLException {
        String name = quote(table);
        if (usesCatalog()) return catalog == null || catalog.isEmpty() ? name : quote(catalog) + "." + name;
        boolean hasSchema = schema != null && !schema.isEmpty();
        if (hasSchema) name = quote(schema) + "." + name;
        if (engine.equals("sqlserver") && catalog != null && !catalog.isEmpty())
            name = quote(catalog) + (hasSchema ? "." : "..") + name;
        return name;
    }

    Reply execute(Operation op, Request req) throws Exception {
        op.timeout = req.timeout;
        op.check();
        Reply out = switch (req.action) {
            case "begin","commit","rollback" -> changeTransaction(req.action);
            case "fetch","release" -> fetch(op,req);
            case "query","batch","explain" -> {
                boolean explain = req.action.equals("explain");
                boolean batch = req.action.equals("batch");
                SqlText.Parsed parsed = SqlText.single(req.sql,engine,mysql,readOnly,explain,batch);
                String sql = parsed.sql();
                if (batch) yield batch(op,req,sql);
                if (flight && req.params.length > 0)
                    throw new SQLException("Doris Flight SQL 不支持通用 JDBC 参数绑定，请使用面板导入或 FE 驱动");
                if (cursors.size() >= 8) throw new SQLException("最多保留 8 个结果集，请关闭其他结果后再执行");
                if (explain) yield explain(op,req,sql);
                Reply result = query(op,req,sql);
                // Do not issue a second SELECT after DML. It would invalidate
                // ROW_COUNT() and similar session-specific diagnostics.
                switch (parsed.verb()) {
                    case "USE","SET","RESET","ALTER","DISCARD" -> refreshContext();
                }
                if (transaction && (mysql || engine.equals("h2") || engine.equals("oracle"))) {
                    switch (parsed.verb()) {
                        case "CREATE","ALTER","DROP","TRUNCATE","RENAME","GRANT","REVOKE" ->
                            result.message = "此类语句可能导致数据库隐式提交，事务标志仅表示 JDBC 自动提交已关闭";
                    }
                }
                yield result;
            }
            default -> new Metadata(this,op,req).execute();
        };
        return withContext(out);
    }

    private Reply fetch(Operation op, Request req) throws Exception {
        Cursor current = cursors.remove(req.cursor);
        if (current == null && req.action.equals("release")) return new Reply();
        if (current == null) throw new SQLException("结果集已释放，请重新执行查询");
        try {
            if (req.action.equals("release")) return new Reply();
            Reply page = current.page(op,req.limit);
            if (page.more) {
                page.cursor = req.cursor;
                cursors.put(page.cursor,current);
            }
            return page;
        } finally {
            if (!cursors.containsKey(req.cursor)) current.close();
        }
    }

    private Reply query(Operation op, Request req, String sql) throws Exception {
        return query(op,req,sql,req.params.length != 0);
    }

    private Reply query(Operation op, Request req, String sql, boolean bind) throws Exception {
        Statement stmt = bind ? conn.prepareStatement(sql) : conn.createStatement();
        boolean held = false;
        try {
            op.watch(stmt);
            // JDBC defaults to forward-only. Keep the positive network fetch
            // hint independent of the UI/export page size. Drivers may ignore
            // it, especially in PostgreSQL-compatible autocommit mode.
            try { stmt.setFetchSize(Math.min(128,req.limit)); }
            catch (SQLException | UnsupportedOperationException ignored) {}
            if (bind) SqlText.bind((PreparedStatement)stmt,req.params,req.types,engine);
            op.check();
            boolean rows = bind ? ((PreparedStatement)stmt).execute() : stmt.execute(sql);
            if (!rows) {
                Reply out = new Reply();
                out.affected = Math.max(0,optional(stmt::getLargeUpdateCount,(long)stmt.getUpdateCount()));
                return out;
            }
            Cursor cursor = new Cursor(stmt,stmt.getResultSet(),sqlite);
            Reply page = cursor.page(op,req.limit);
            if (page.more) {
                page.cursor = UUID.randomUUID().toString();
                cursors.put(page.cursor,cursor);
                held = true;
                if (isPg(engine) && !transaction)
                    page.message = "自动提交时驱动可能缓存全部结果，大查询可按主键范围分批，或开启事务查询并在读取后及时结束事务";
            }
            return page;
        } finally {
            if (!held) stmt.close();
        }
    }

    private Reply batch(Operation op, Request req, String sql) throws Exception {
        if (readOnly) throw new SQLException("当前连接为只读模式", "25006");
        if (req.batch.length == 0 || req.batch[0].length == 0)
            throw new SQLException("请提供批处理参数");
        for (String[] row : req.batch) {
            if (row.length != req.batch[0].length) throw new SQLException("批处理每行参数数量必须相同");
        }
        if (flight) {
            String insert = FlightInsert.build(sql,req);
            try (Statement stmt = conn.createStatement()) {
                op.watch(stmt);
                stmt.execute(insert);
                Reply out = new Reply();
                out.affected = Math.max(0,stmt.getUpdateCount());
                if (out.affected == 0) out.message = "Doris Flight SQL 未提供影响行数，请刷新数据核对";
                return out;
            }
        }
        boolean atomic = !transaction && !NO_JDBC_TX.contains(engine)
            && optional(() -> conn.getMetaData().supportsTransactions(),false);
        if (atomic) changeTransaction("begin");
        Reply result = new Reply();
        try {
            try (PreparedStatement stmt = conn.prepareStatement(sql)) {
                op.watch(stmt);
                for (String[] values : req.batch) {
                    op.check();
                    SqlText.bind(stmt,values,req.types,engine);
                    stmt.addBatch();
                }
                op.check();
                for (int count : stmt.executeBatch()) {
                    if (count == Statement.EXECUTE_FAILED) throw new SQLException("批处理存在失败的记录");
                    if (count == Statement.SUCCESS_NO_INFO) result.message = "驱动未提供完整的影响行数";
                    else result.affected += count;
                }
            }
            op.check();
        } catch (Exception err) {
            if (atomic) changeTransaction("rollback");
            else if (!transaction || err instanceof BatchUpdateException) {
                String note = transaction ? "请检查事务并回滚失败的批次" : "此驱动无法保证原子批处理，可能已部分写入";
                SQLException sqlErr = err instanceof SQLException e ? e : new SQLException(err);
                throw new SQLException(note + "：" + sqlErr.getMessage(),sqlErr.getSQLState(),sqlErr.getErrorCode());
            }
            throw err;
        }
        if (atomic) changeTransaction("commit");
        else if (!transaction) result.message = "驱动未保证事务回滚，批次按驱动默认方式执行，请核对写入结果";
        return result;
    }

    private Reply changeTransaction(String action) throws SQLException {
        if (action.equals("begin")) {
            if (transaction) throw new SQLException("已有未提交的事务");
            if (NO_JDBC_TX.contains(engine) || !optional(() -> conn.getMetaData().supportsTransactions(),true))
                throw new SQLException("当前引擎的 JDBC 连接无法保证事务回滚，面板不提供事务控制");
            releaseAll();
            conn.setAutoCommit(false);
            transaction = true;
        } else {
            if (!transaction) throw new SQLException("当前没有活动事务");
            releaseAll();
            if (action.equals("commit")) conn.commit();
            else conn.rollback();
            conn.setAutoCommit(true);
            transaction = false;
            if (isPg(engine)) refreshContext();
        }
        return new Reply();
    }

    private Reply explain(Operation op, Request req, String sql) throws Exception {
        switch (engine) {
            case "sqlite": return query(op,req,"EXPLAIN QUERY PLAN " + sql);
            case "sqlserver": {
                try (Statement s = conn.createStatement()) {
                    op.watch(s);
                    s.execute("SET SHOWPLAN_XML ON");
                    try { return query(op,req,sql); }
                    finally { s.execute("SET SHOWPLAN_XML OFF"); }
                }
            }
            case "oracle": {
                if (readOnly) throw new SQLException("Oracle 执行计划需要 PLAN_TABLE 写入权限");
                String id = "AG" + Long.toUnsignedString(UUID.randomUUID().getMostSignificantBits(),16);
                try (PreparedStatement s = conn.prepareStatement("EXPLAIN PLAN SET STATEMENT_ID = '" + id + "' FOR " + sql)) {
                    op.watch(s);
                    SqlText.bind(s,req.params,req.types,engine);
                    s.execute();
                }
                return query(op,req,"SELECT PLAN_TABLE_OUTPUT FROM TABLE(DBMS_XPLAN.DISPLAY('PLAN_TABLE','" + id + "'))",false);
            }
            default: return query(op,req,"EXPLAIN " + sql);
        }
    }

    private void releaseAll() {
        for (Cursor c : cursors.values()) c.close();
        cursors.clear();
    }

    void close() {
        releaseAll();
        if (conn != null) {
            if (transaction) try { conn.rollback(); } catch (SQLException ignored) {}
            try { conn.close(); } catch (SQLException ignored) {}
        }
        password = null;
    }
}
