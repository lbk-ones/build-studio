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
    String compatibility = "";
    MetadataAdapter metadata;
    private String currentNamespace = "";
    Set<String> objectKinds;
    boolean canReadViewDependencies;
    private IdentifierDialect identifiers;
    boolean transaction, readOnly, mysql, sqlite, flight, dorisFE;
    private final Map<String,PageSource> cursors = new HashMap<>();
    private String exportCursor;
    private final OracleScript oracleScript = new OracleScript();
    private static final Set<String> MYSQL = Set.of("mysql","mariadb","doris","starrocks","tidb","oceanbase");
    // Their JDBC adapters may emulate MySQL metadata, but setting autocommit
    // to false does not guarantee that ROLLBACK undoes even a single INSERT.
    private static final Set<String> NO_JDBC_TX = Set.of("doris","starrocks","clickhouse","hive","trino");
    private static final Set<String> POSTGRES = Set.of("opengauss","gaussdb","kingbase","vastbase","postgresql");
    static boolean isMySQL(String engine) { return MYSQL.contains(engine); }
    static boolean isPg(String engine) { return POSTGRES.contains(engine); }
    boolean usesCatalog() { return identifiers.catalogOnly(); }
    boolean hasCatalogParent() { return engine.equals("doris") || engine.equals("starrocks"); }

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
        mysql = isMySQL(engine);
        sqlite = engine.equals("sqlite");
        flight = engine.equals("doris") && className.startsWith("org.apache.arrow.");
        dorisFE = engine.equals("doris") && className.equals("com.mysql.cj.jdbc.Driver");
        Properties props = new Properties();
        for (int i=data.count(128); i>0; i--) props.setProperty(data.text(),data.text());
        String[] candidates = data.row(false);
        String namespace = data.text(), quote = data.text();
        data.finish();
        metadata = MetadataAdapter.forEngine(engine);
        if (!user.isEmpty()) props.setProperty("user",user);
        if (!password.isEmpty()) props.setProperty("password",password);
        if (!trustedCertificate.isEmpty()) configureTrust(trustedCertificate,props);
        boolean irisTLS = engine.equals("iris") && url.endsWith("/:::true");
        if (irisTLS) Iris.configureTLS();
        if (engine.equals("postgresql")) {
            // pgJDBC's default readOnlyMode only covers explicit transactions.
            if (readOnly) props.setProperty("readOnlyMode","always");
            props.putIfAbsent("maxResultBuffer","32M");
            props.putIfAbsent("adaptiveFetch","true");
            props.putIfAbsent("adaptiveFetchMaximum",Integer.toString(Postgres.FETCH_ROWS));
            props.putIfAbsent("defaultRowFetchSize",Integer.toString(Postgres.FETCH_ROWS));
        }
        if (engine.equals("opengauss")) {
            // The -og driver's extended Statement parser splits semicolons
            // inside Dolphin backticks. Send the editor's already-delimited
            // statement intact and retain native binding for prepared SQL.
            props.putIfAbsent("preferQueryMode","extendedForPrepared");
        }
        if (engine.equals("hive")) {
            Hive.checkRuntime(className);
            if (url.endsWith(";ssl=true")) HiveTLS.configure();
            props.putIfAbsent("hiveconf:hive.resultset.use.unique.column.names","false");
        }
        if (className.equals("com.mysql.cj.jdbc.Driver") && engine.equals("mysql"))
            props.putIfAbsent("useCursorFetch","true");
        // Streaming must not inject SET net_write_timeout into a Doris session.
        if (dorisFE) props.setProperty("netTimeoutForStreamingResults","0");
        if (!flight && hasCatalogParent())
            props.putIfAbsent("rewriteBatchedStatements","true");
        DriverManager.setLoginTimeout(30);
        // Instantiate exactly the class the Agent resolved, even when multiple
        // classpath services implement the same JDBC URL scheme.
        Driver driver = Class.forName(className).asSubclass(Driver.class).getDeclaredConstructor().newInstance();
        if (irisTLS) Iris.requireSecureDriver(driver);
        conn = driver.connect(url,props);
        if (conn == null) throw new SQLException("所选 JDBC 驱动不支持此连接地址");
        // A, B and PG databases can coexist on one Gauss server. Never
        // change the database's sql_mode just to generate identifiers.
        if (engine.equals("opengauss") || engine.equals("gaussdb")) {
            compatibility = optional(() -> {
                try (Statement s = conn.createStatement(); ResultSet rs = s.executeQuery("SHOW sql_compatibility")) {
                    return rs.next() ? rs.getString(1).strip().toUpperCase(Locale.ROOT) : "";
                }
            },"");
        }
        identifiers = new IdentifierDialect(namespace,compatibility.equals("B") ? '`' : quote.charAt(0),engine.equals("hive"));
        if (flight && !database.isEmpty()) {
            try (Statement stmt = conn.createStatement()) { stmt.execute("USE " + quote(database)); }
        }
        if (readOnly) {
            if (sqlite) {
                try (Statement stmt = conn.createStatement()) { stmt.execute("PRAGMA query_only=ON"); }
            } else if (engine.equals("postgresql") || engine.equals("dm")) {
                conn.setReadOnly(true);
                if (engine.equals("dm") && !conn.isReadOnly())
                    throw new SQLException("达梦驱动未启用只读模式，请检查连接兼容设置","25006");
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
        if (engine.equals("trino")) {
            // Trino connects lazily. Its validateConnection endpoint rejects
            // valid unauthenticated HTTP deployments. A real query exercises
            // authentication and gives us the coordinator's version.
            try (Statement s = conn.createStatement()) {
                s.setQueryTimeout(30);
                try (ResultSet rs = s.executeQuery("SELECT version()")) {
                    if (!rs.next()) throw new SQLException("Trino 未返回版本信息");
                    out.version = rs.getString(1);
                }
            }
        } else out.version = optional(() -> conn.getMetaData().getDatabaseProductVersion(),"");
        // These drivers may advertise the MySQL or PostgreSQL wire protocol
        // version instead of the database release that the user connected to.
        if (hasCatalogParent()) {
            out.product = engine.equals("doris") ? "Apache Doris" : "StarRocks";
            String build = optional(() -> {
                try (Statement stmt = conn.createStatement();
                     ResultSet rs = stmt.executeQuery("SHOW VARIABLES LIKE 'version_comment'")) {
                    return rs.next() ? rs.getString(2) : null;
                }
            },"");
            if (!build.isBlank()) out.version = build.replaceFirst("(?i)^doris version doris-", "");
        } else if (engine.equals("tidb")) {
            out.product = "TiDB";
            String build = optional(() -> {
                try (Statement stmt = conn.createStatement(); ResultSet rs = stmt.executeQuery("SELECT VERSION()")) {
                    return rs.next() ? rs.getString(1) : null;
                }
            },out.version);
            out.version = build.replaceFirst("(?i)^.*?-TiDB-v?", "");
        } else if (engine.equals("dm")) {
            // The JDBC metadata only reports the generic 8.0.0.0. ID_CODE
            // is also available to ordinary users who cannot query V$VERSION.
            String build = optional(() -> {
                try (Statement stmt = conn.createStatement(); ResultSet rs = stmt.executeQuery("SELECT ID_CODE() FROM DUAL")) {
                    return rs.next() ? rs.getString(1) : null;
                }
            },"").strip().replaceFirst("^-+","");
            if (!build.isEmpty()) out.version = out.version.isEmpty() ? build : out.version + " (" + build + ")";
        } else if (engine.equals("opengauss") || engine.equals("gaussdb")) {
            boolean gaussDB = engine.equals("gaussdb");
            out.product = gaussDB ? "GaussDB" : "openGauss";
            String build = optional(() -> {
                try (Statement stmt = conn.createStatement(); ResultSet rs = stmt.executeQuery("SELECT version()")) {
                    return rs.next() ? rs.getString(1) : null;
                }
            },"");
            // The GaussDB JDBC metadata can report 9.2.4 for kernel 507.0.T1.
            String product = gaussDB ? "GaussDB\\s+Kernel" : "openGauss";
            Matcher version = Pattern.compile("(?i)" + product + "\\s+([^\\s)]+)").matcher(build);
            if (version.find()) out.version = version.group(1);
        }
        objectKinds = metadata.discover(this,candidates,out.version);
        out.currentNamespace = currentNamespace;
        out.objectKinds.addAll(objectKinds);
        if (engine.equals("generic") && schema.isEmpty())
            out.schemaSupported = MetadataAdapter.schemaSupported(optional(conn::getMetaData,null));
        String sessionSQL = switch (engine) {
            case "postgresql" -> "SELECT pg_backend_pid()";
            case "sqlserver" -> "SELECT @@SPID";
            case "mysql", "mariadb", "tidb" -> "SELECT CONNECTION_ID()";
            default -> "";
        };
        if (!sessionSQL.isEmpty()) out.serverId = optional(() -> {
            try (Statement s = conn.createStatement(); ResultSet r = s.executeQuery(sessionSQL)) {
                return r.next() ? r.getString(1) : "";
            }
        },"");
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
        if (engine.equals("hive")) {
            // HiveServer2 returns a Hive database in JDBC's schema slot.
            catalog = optional(conn::getSchema,catalog);
            return;
        }
        catalog = optional(conn::getCatalog,catalog);
        if (!usesCatalog()) schema = optional(conn::getSchema,engine.equals("postgresql") ? "" : schema);
        // IRIS returns SQLUSER as the active schema, but SQLUser in getSchemas().
        if (engine.equals("iris") && schema.equalsIgnoreCase("SQLUser")) schema = "SQLUser";
        if (mysql || engine.equals("clickhouse")) {
            String sql = mysql ? "SELECT DATABASE()" : "SELECT currentDatabase()";
            catalog = optional(() -> {
                try (Statement s=conn.createStatement(); ResultSet rs=s.executeQuery(sql)) {
                    // A catalog switch can clear DATABASE(). Do not carry a
                    // same-named database from the previous catalog forward.
                    return rs.next() ? Objects.toString(rs.getString(1),"") : null;
                }
            },catalog);
        }
        // Keep JDBC's database in catalog. These engines have no independent
        // SQL schema, so that wire slot carries the parent data catalog.
        currentNamespace = metadata.currentNamespace(conn);
        if (hasCatalogParent()) schema = currentNamespace;
        if (!usesCatalog() && schema.isEmpty() && Set.of("db2","oracle","dm","gbase").contains(engine))
            schema = optional(() -> conn.getMetaData().getUserName(),schema);
    }

    private Reply withContext(Reply out) {
        if (!out.objectKinds.isEmpty()) {
            out.definitionKinds.addAll(out.objectKinds);
            out.definitionKinds.retainAll(metadata.definitionKinds());
        }
        out.catalog = catalog;
        out.schema = schema;
        return out;
    }

    char identifierQuote() { return identifiers.open(); }

    String quote(String identifier) throws SQLException { return identifiers.quote(identifier); }

    String qualified(Request req) throws SQLException {
        return qualified(req.catalog,req.schema,req.table);
    }

    String qualified(String catalog, String schema, String table) throws SQLException {
        if (hasCatalogParent() && schema != null && !schema.isEmpty()) {
            if (catalog == null || catalog.isEmpty()) throw new SQLException("请先选择该 Catalog 下的数据库");
            return quote(schema) + "." + quote(catalog) + "." + quote(table);
        }
        return identifiers.qualified(catalog,schema,table);
    }

    Reply execute(Operation op, Request req) throws Exception {
        op.timeout = req.timeout;
        op.check();
        // A pool health check must never close a pending export or issue SQL
        // inside the user's transaction.
        if (req.action.equals("validate")) {
            try {
                if (conn.isClosed() || (!transaction && cursors.isEmpty() && !conn.isValid(req.timeout)))
                    throw new SQLException("数据库连接检测失败","08003");
            } catch (SQLFeatureNotSupportedException | UnsupportedOperationException | AbstractMethodError unsupported) {
                // Older drivers may not implement Connection.isValid.
            }
            return withContext(new Reply());
        }
        // A cancelled controller may have missed the initial cursor ID.
        // Never let unrelated work enter the export's private transaction.
        if (exportCursor != null && !(exportCursor.equals(req.cursor)
                && (req.action.equals("fetch") || req.action.equals("release")))) finishExport();
        Reply out = switch (req.action) {
            case "begin","commit","rollback" -> changeTransaction(req.action);
            case "deleteRows" -> deleteRows(op,req);
            case "fetch","release" -> fetch(op,req);
            case "query","pooledRead","batch","explain","export","browse" -> {
                boolean explain = req.action.equals("explain");
                boolean batch = req.action.equals("batch");
                boolean export = req.action.equals("export");
                boolean browse = req.action.equals("browse");
                boolean oracleQuery = engine.equals("oracle") && req.action.equals("query") && !readOnly;
                boolean autoCommit = oracleQuery && !transaction && conn.getAutoCommit();
                SqlText.Parsed parsed = SqlText.single(req.sql,engine,compatibility,readOnly || export || browse || req.action.equals("pooledRead"),explain,batch,autoCommit);
                String sql = parsed.sql();
                if (oracleQuery && (parsed.verb().equals("SERVEROUTPUT") || parsed.verb().equals("COMMIT")))
                    yield oracleScript.command(conn,op,parsed);
                if (export && !parsed.verb().equals("SELECT"))
                    throw new SQLException("全量导出仅支持单条 SELECT 查询");
                if (batch) yield batch(op,req,sql);
                if (flight && req.params.length > 0)
                    throw new SQLException("Doris Flight SQL 不支持通用 JDBC 参数绑定，请使用面板导入或 FE 驱动");
                if (cursors.size() >= 8) throw new SQLException("最多保留 8 个结果集，请关闭其他结果后再执行");
                if (explain) yield explain(op,req,parsed);
                if (browse) yield firstPage(op,req.limit,engine.equals("postgresql")
                    ? new PostgresBrowse(this,req,parsed) : new TableBrowse(this,req,parsed));
                if (export && !transaction && engine.equals("postgresql")) yield streamExport(op,req,sql);
                Reply result = query(op,req,sql,parsed.verb());
                if (oracleQuery && result.columns.isEmpty()) oracleScript.readOutput(conn,op,result);
                // Do not issue a second SELECT after DML. It would invalidate
                // ROW_COUNT() and similar session-specific diagnostics.
                switch (parsed.verb()) {
                    case "USE","SET","RESET","ALTER","DISCARD","SWITCH" -> {
                        String previous = currentNamespace;
                        refreshContext();
                        if (!previous.equals(currentNamespace)) {
                            result.currentNamespace = currentNamespace;
                            result.objectKinds.addAll(objectKinds);
                        }
                    }
                }
                if (transaction && (mysql || engine.equals("h2") || engine.equals("oracle") || engine.equals("dm"))) {
                    switch (parsed.verb()) {
                        case "CREATE","ALTER","DROP","TRUNCATE","RENAME","GRANT","REVOKE" ->
                            result.message = engine.equals("dm")
                                ? "达梦执行 DDL 前会隐式提交此前的操作。DDL 本身能否回滚取决于 DDL_AUTO_COMMIT 等设置"
                                : "此类语句可能导致数据库隐式提交，事务标志仅表示 JDBC 自动提交已关闭";
                    }
                }
                yield result;
            }
            default -> new Metadata(this,op,req).execute();
        };
        return withContext(out);
    }

    private Reply firstPage(Operation op, int limit, PageSource source) throws Exception {
        Reply page = source.page(op,limit);
        if (page.more) {
            page.cursor = UUID.randomUUID().toString();
            cursors.put(page.cursor,source);
        }
        return page;
    }

    private Reply fetch(Operation op, Request req) throws Exception {
        PageSource current = cursors.remove(req.cursor);
        if (current == null && req.action.equals("release")) return new Reply();
        if (current == null) throw new SQLException("结果集已释放，请重新执行查询");
        boolean discard = false;
        try {
            if (req.action.equals("release")) return new Reply();
            Reply page = current.page(op,req.limit);
            if (page.more) {
                page.cursor = req.cursor;
                cursors.put(page.cursor,current);
            }
            return page;
        } catch (Exception failure) {
            discard = dorisFE && (op.cancelled() || AgentJdbc.unsafeDorisResponse(failure));
            throw failure;
        } finally {
            if (!discard && !cursors.containsKey(req.cursor)) current.close();
            if (req.cursor.equals(exportCursor) && !cursors.containsKey(req.cursor)) finishExport();
        }
    }

    // pgJDBC fetches the full response in auto-commit. Open a short-lived
    // read-only transaction for a full export, without changing an existing
    // user transaction or releasing other (already buffered) editor results.
    private Reply streamExport(Operation op, Request req, String sql) throws Exception {
        beginPrivateRead(op);
        try {
            Reply page = query(op,req,sql,"SELECT");
            exportCursor = page.cursor;
            return page;
        } finally {
            if (exportCursor == null) finishExport();
        }
    }

    private void finishExport() throws SQLException {
        if (exportCursor != null) {
            PageSource cursor = cursors.remove(exportCursor);
            if (cursor != null) cursor.close();
            exportCursor = null;
        }
        endPrivateRead();
    }

    void beginPrivateRead(Operation op) throws SQLException {
        if (transaction || !conn.getAutoCommit()) throw new SQLException("已有活动事务，请使用普通查询");
        conn.setAutoCommit(false);
        try (Statement control = conn.createStatement()) {
            op.watch(control);
            control.execute("SET TRANSACTION READ ONLY");
        } catch (SQLException | RuntimeException failed) {
            endPrivateRead();
            throw failed;
        }
    }

    void endPrivateRead() throws SQLException {
        try {
            // A fatal pgJDBC buffer/transport error may already have closed
            // the socket. Preserve the original diagnostic, not "closed".
            if (conn.isClosed()) return;
            conn.rollback();
            conn.setAutoCommit(true);
        } catch (SQLException failed) {
            // Resuming automatic commits after a failed rollback is unsafe.
            try { conn.close(); } catch (SQLException close) { failed.addSuppressed(close); }
            throw failed;
        }
    }

    // A positive fetch size leaves Connector/J buffering the entire Doris
    // response. Its forward-only text stream requires Integer.MIN_VALUE.
    static void fetchSize(Statement stmt, int hint, boolean stream) throws SQLException {
        if (stream) stmt.setFetchSize(Integer.MIN_VALUE);
        else {
            try { stmt.setFetchSize(hint); }
            catch (SQLException | UnsupportedOperationException ignored) {}
        }
    }

    private Reply query(Operation op, Request req, String sql, String verb) throws Exception {
        boolean dmPlan = verb.equals("EXPLAIN") && engine.equals("dm");
        boolean stream = dorisFE && (verb.equals("SELECT") || verb.equals("WITH") || verb.equals("SHOW"));
        if (dmPlan && req.params.length > 0)
            throw new SQLException("达梦 EXPLAIN 不支持 JDBC 参数，请在编辑器中填写查询常量","0A000");
        // Keep extended protocol fetches for ordinary openGauss transaction
        // reads. Do not treat a native JSON ? operator as a bind marker.
        boolean cursorRead = transaction && engine.equals("opengauss") && !sql.contains("?")
            && !(sql.indexOf(96)>=0 && sql.contains(";"))
            && (sql.regionMatches(true,0,"SELECT",0,6) || sql.regionMatches(true,0,"WITH",0,4));
        boolean bind = req.params.length != 0 || cursorRead;
        Statement stmt = bind ? conn.prepareStatement(sql) : conn.createStatement();
        boolean held = false;
        try {
            op.watch(stmt);
            int fetchRows = engine.equals("postgresql") ? Postgres.FETCH_ROWS : 128;
            fetchSize(stmt,Math.min(fetchRows,req.limit),stream);
            if (bind) SqlText.bind((PreparedStatement)stmt,req.params,req.types,engine);
            op.check();
            boolean rows = op.execute(() -> bind ? ((PreparedStatement)stmt).execute() : stmt.execute(sql));
            if (!rows) {
                if (dmPlan) return firstPage(op,req.limit,new DamengPlan(stmt));
                Reply out = new Reply();
                // Oracle consumes its update count on the first read. An
                // eagerly evaluated fallback would turn successful DML into 0.
                try { out.affected = Math.max(0,stmt.getLargeUpdateCount()); }
                catch (SQLException | UnsupportedOperationException | AbstractMethodError unsupported) {
                    out.affected = Math.max(0,stmt.getUpdateCount());
                }
                if (engine.equals("oracle")) {
                    SQLWarning warning = stmt.getWarnings();
                    if (warning != null) OracleScript.compilation(this,op,req,sql,warning,out);
                }
                return out;
            }
            Cursor cursor = new Cursor(stmt,stmt.getResultSet(),sqlite,stream);
            Reply page = firstPage(op,req.limit,cursor);
            if (page.more) {
                held = true;
                if (isPg(engine) && !transaction && !req.action.equals("export"))
                    page.message = "自动提交时驱动可能缓存全部结果，大查询可按主键范围分批，或开启事务查询并在读取后及时结束事务";
            }
            return page;
        } catch (Exception failure) {
            // The worker exits on a broken or cancelled stream. Do not
            // drain an unbounded result while the caller waits for it.
            held = stream && (op.cancelled() || AgentJdbc.unsafeDorisResponse(failure));
            throw failure;
        } finally {
            if (!held) stmt.close();
        }
    }

    // Grid deletes require exactly one match per original row. JDBC batch
    // counts may report SUCCESS_NO_INFO, so reuse a single prepared statement
    // and check every update before committing. Never commit the user's work.
    private Reply deleteRows(Operation op, Request req) throws SQLException {
        if (readOnly) throw new SQLException("当前连接为只读模式", "25006");
        String sql = SqlText.single(req.sql,engine,compatibility,false,false,true).sql();
        if (!sql.startsWith("DELETE FROM " + qualified(req) + " WHERE ") || req.params.length != 0 ||
                req.batch.length < 2 || req.types.length == 0)
            throw new SQLException("批量删除需要指定表和逐行校验参数");
        for (String[] row : req.batch) if (row.length != req.types.length)
            throw new SQLException("删除参数与表结构不匹配");
        if (NO_JDBC_TX.contains(engine) || !optional(() -> conn.getMetaData().supportsTransactions(),false))
            throw new SQLException("此连接不支持事务，无法安全批量删除","0A000");
        if (conn.getAutoCommit() == transaction) throw new SQLException("连接事务状态已改变，请刷新后重试");
        // A MySQL server can expose transactional and non-transactional
        // tables through the same JDBC connection.
        if (engine.equals("mysql") || engine.equals("mariadb")) {
            String transactional = new Metadata(this,op,req).scalar(
                "SELECT CASE WHEN COUNT(*)=1 THEN MAX(e.TRANSACTIONS) END FROM information_schema.TABLES t " +
                "JOIN information_schema.ENGINES e ON t.ENGINE=e.ENGINE " +
                "WHERE t.TABLE_SCHEMA=COALESCE(NULLIF(?,''),DATABASE()) AND t.TABLE_NAME=?",1,req.catalog,req.table);
            if (!"YES".equalsIgnoreCase(transactional))
                throw new SQLException("无法确认该表支持事务，未执行批量删除","0A000");
        }
        Savepoint mark = null;
        if (transaction) {
            if (!optional(() -> conn.getMetaData().supportsSavepoints(),false))
                throw new SQLException("当前事务不支持保存点。请先处理已有事务，再批量删除","0A000");
            mark = conn.setSavepoint();
            if (mark == null) throw new SQLException("无法创建保存点，未执行批量删除","0A000");
        } else {
            conn.setAutoCommit(false);
        }
        Reply result = new Reply();
        boolean committing = false, reset = false;
        try {
            if (conn.getAutoCommit()) throw new SQLException("驱动未关闭自动提交，未执行批量删除","0A000");
            try (PreparedStatement stmt = conn.prepareStatement(sql)) {
                op.watch(stmt);
                for (String[] row : req.batch) {
                    op.check();
                    SqlText.bind(stmt,row,req.types,engine);
                    int count = stmt.executeUpdate();
                    if (count != 1) throw new SQLException("选区第 " + (result.affected + 1) +
                        " 条记录" + (count == 0 ? "已被更新或删除" : "的影响行数异常") + "，请刷新后核对","40001");
                    result.affected++;
                }
            }
            op.check();
            if (!transaction) {
                committing = true;
                conn.commit();
                reset = true;
            }
        } catch (SQLException | RuntimeException | LinkageError failed) {
            try {
                if (transaction) conn.rollback(mark);
                else conn.rollback();
                reset = true;
            } catch (SQLException | RuntimeException | LinkageError rollback) {
                // Re-enabling auto-commit could commit a partial delete.
                if (!transaction) conn.close();
                throw new SQLException("批量删除回滚失败，请核对数据和事务状态。" + failed.getMessage(),
                    rollback instanceof SQLException e ? e.getSQLState() : null,failed);
            }
            SQLException cause = failed instanceof SQLException e ? e : new SQLException(failed);
            String detail = committing ? "批量删除提交状态未知，请刷新核对。" : "已回滚本次删除。";
            throw new SQLException(detail + failed.getMessage(),cause.getSQLState(),cause.getErrorCode(),failed);
        } finally {
            if (transaction) {
                try { conn.releaseSavepoint(mark); }
                catch (SQLException | UnsupportedOperationException | AbstractMethodError ignored) { /* Optional in JDBC. */ }
            } else if (reset) {
                try { conn.setAutoCommit(true); }
                catch (SQLException failed) {
                    conn.close();
                    throw new SQLException("批量删除后连接状态异常，请重新连接并核对数据","08003",failed);
                }
            }
        }
        return result;
    }

    private Reply batch(Operation op, Request req, String sql) throws Exception {
        if (readOnly) throw new SQLException("当前连接为只读模式", "25006");
        if (req.batch.length == 0 || req.batch[0].length == 0)
            throw new SQLException("请提供批处理参数");
        for (String[] row : req.batch) {
            if (row.length != req.batch[0].length) throw new SQLException("批处理每行参数数量必须相同");
        }
        if (flight || engine.equals("hive")) {
            String insert = FlightInsert.build(sql,req,!flight);
            try (Statement stmt = conn.createStatement()) {
                op.watch(stmt);
                op.execute(() -> stmt.execute(insert));
                Reply out = new Reply();
                out.affected = Math.max(0,optional(stmt::getUpdateCount,-1));
                if (out.affected == 0) out.message = (flight ? "Doris Flight SQL" : "HiveServer2")
                    + " 未提供影响行数，请刷新数据核对";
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
                for (int count : op.execute(stmt::executeBatch)) {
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

    private Reply explain(Operation op, Request req, SqlText.Parsed parsed) throws Exception {
        String sql = parsed.sql();
        switch (engine) {
            case "sqlite": return query(op,req,"EXPLAIN QUERY PLAN " + sql,"EXPLAIN");
            case "sqlserver": return EnterprisePlan.sqlServer(this,op,req,parsed);
            case "oracle", "db2": return EnterprisePlan.explain(this,op,req,sql);
            default: return query(op,req,"EXPLAIN " + sql,"EXPLAIN");
        }
    }

    private void releaseAll() {
        for (PageSource c : cursors.values()) {
            try { c.close(); } catch (SQLException ignored) {}
        }
        cursors.clear();
    }

    void close() {
        releaseAll();
        if (conn != null) {
            if (transaction || exportCursor != null) try { conn.rollback(); } catch (SQLException ignored) {}
            try { conn.close(); } catch (SQLException ignored) {}
        }
        password = null;
    }
}
