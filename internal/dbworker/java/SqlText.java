import java.math.BigDecimal;
import java.nio.charset.StandardCharsets;
import java.sql.*;
import java.time.*;
import java.util.*;

// Lightweight statement boundary check for the editor. Read-only filtering is
// a guardrail. Database privileges remain the authority (e.g. stored functions).
final class SqlText {
    private static final Set<String> TX = Set.of("START","BEGIN","COMMIT","ROLLBACK","ABORT",
        "END","SAVEPOINT","RELEASE","XA");
    private static final Set<String> READ = Set.of("SELECT","WITH","VALUES","TABLE","SHOW",
        "DESC","DESCRIBE","EXPLAIN");
    private static final Set<String> WRITE = Set.of("INSERT","UPDATE","DELETE","REPLACE","TRUNCATE",
        "MERGE","DROP","ALTER","CREATE","RENAME","GRANT","REVOKE","CALL","EXEC","EXECUTE",
        "OUTFILE","DUMPFILE","COPY","LOAD","ATTACH","DETACH","LOCK","INTO","ANALYZE",
        "NEXTVAL","SETVAL","NEXT","SET","PROCEDURE","FILE_WRITE","FILE_READ","CSVWRITE","CSVREAD",
        "LINK_SCHEMA","RUNSCRIPT","SCRIPT","BACKUP","SHUTDOWN","LOAD_EXTENSION","WRITEFILE","READFILE");
    private static final Set<String> BATCH = Set.of("INSERT","UPDATE","DELETE","MERGE","REPLACE","UPSERT");
    private static final Set<String> PLAN = Set.of("SELECT","WITH","VALUES","TABLE");
    private static final Set<String> SHOW_CREATE = Set.of("TABLE","VIEW","DATABASE","SCHEMA");

    record Parsed(String sql, String verb, List<Integer> planMarkers, boolean ordered) {}

    static Parsed single(String raw, String engine, boolean readOnly, boolean explain, boolean batch)
            throws SQLException {
        return single(raw,engine,"",readOnly,explain,batch);
    }

    static Parsed single(String raw, String engine, String compatibility, boolean readOnly, boolean explain, boolean batch)
            throws SQLException {
        return single(raw,engine,compatibility,readOnly,explain,batch,false);
    }

    static Parsed single(String raw, String engine, String compatibility, boolean readOnly, boolean explain, boolean batch,
            boolean oracleAutoCommit) throws SQLException {
        String sql = raw.strip();
        if (sql.isEmpty() || sql.indexOf(0) >= 0) throw new SQLException("请输入有效的 SQL 语句");
        boolean pg = DbSession.isPg(engine) || engine.equals("duckdb");
        boolean mysql = DbSession.isMySQL(engine);
        boolean tsql = engine.equals("sqlserver");
        boolean sqlite = engine.equals("sqlite");
        boolean plsql = engine.equals("oracle") || engine.equals("dm");
        boolean gauss = engine.equals("opengauss") || engine.equals("gaussdb");
        boolean dolphin = gauss && compatibility.equals("B");
        boolean clickhouse = engine.equals("clickhouse");
        boolean tidb = engine.equals("tidb");
        // The slash on a line by itself is a client delimiter, not PL/SQL.
        if ((plsql || gauss) && sql.endsWith("/")) {
            int line = sql.lastIndexOf('\n');
            if (line >= 0 && sql.substring(line+1).strip().equals("/")
                    && sql.substring(0,line).stripTrailing().endsWith(";"))
                sql = sql.substring(0,line).stripTrailing();
        }
        Body body = null;
        if (!readOnly && !explain && !batch && (mysql || sqlite || plsql || gauss))
            body = new Body(mysql,sqlite,plsql,gauss,oracleAutoCommit && engine.equals("oracle"));
        String first = null;
        boolean restricted = readOnly || explain;
        EnterpriseBlock compound = !restricted && !batch && (tsql || engine.equals("db2"))
            ? new EnterpriseBlock(tsql) : null;
        boolean olap = engine.equals("doris") || engine.equals("starrocks");
        boolean hive = engine.equals("hive");
        if (hive && restricted && sql.contains("${")) throw denied();
        boolean afterFetch = false, expectParen = false, expectCount = false, unsafeFunction = false;
        ShowPrefix show = ShowPrefix.NONE;
        List<Integer> planMarkers = null;
        int end = -1;
        int depth = 0;
        boolean ordered = false, dmExplain = false;
        boolean backslash = false;
        for (int i=0; i<sql.length();) {
            char c = sql.charAt(i);
            if (Character.isWhitespace(c)) { i++; continue; }
            if ((sql.startsWith("--",i) && (!mysql || olap || i+2 == sql.length() || Character.isWhitespace(sql.charAt(i+2))))
                    || ((mysql || clickhouse || dolphin) && c == '#')) {
                int newline = i;
                while (newline < sql.length() && "\n\r".indexOf(sql.charAt(newline)) < 0) newline++;
                i = newline;
                continue;
            }
            if (sql.startsWith("/*",i)) {
                if (sql.startsWith("/*!",i) || sql.startsWith("/*M!",i))
                    throw new SQLException("不支持可执行的 SQL 条件注释");
                if (tidb && sql.regionMatches(true,i,"/*T!",0,4)) {
                    // SHOW CREATE TABLE embeds AUTO_RANDOM and CLUSTERED
                    // attributes in these comments. Preserve the raw DDL,
                    // but never allow a directive in a read-only operation.
                    if (restricted || batch) throw denied();
                    int stop = sql.indexOf("*/",i+4);
                    if (end >= 0 || stop < 0 || sql.substring(i+4,stop).indexOf(';') >= 0)
                        throw new SQLException("无效的 TiDB 条件注释");
                }
                int nesting = 1;
                i += 2;
                while (i < sql.length() && nesting > 0) {
                    if ((pg || tsql) && sql.startsWith("/*",i)) { nesting++; i+=2; }
                    else if (sql.startsWith("*/",i)) { nesting--; i+=2; }
                    else i++;
                }
                if (nesting != 0) throw new SQLException("SQL 注释未闭合");
                continue;
            }
            if (end >= 0) throw new SQLException("每次请执行一条 SQL 语句");
            // Recognize only these read-only constructions, including comments
            // between tokens. Continue checking every word inside arguments.
            if (expectParen && c != '(' || expectCount && (c < '0' || c > '9') && c != '?')
                throw denied();
            if (unsafeFunction && c == '(') throw denied();
            if (show.incomplete() && !Character.isLetter(c)) throw denied();
            unsafeFunction = expectParen = expectCount = false;
            boolean fetch = afterFetch;
            afterFetch = false;
            ShowPrefix prefix = show;
            show = ShowPrefix.NONE;
            if (c == ';') {
                if ((body == null || !body.internal()) && (compound == null || !compound.internal()))
                    end = body != null && body.oracleBlock() ? i+1 : i;
                i++;
                continue;
            }
            if (plsql && (c == 'q' || c == 'Q') && i+2 < sql.length() && sql.charAt(i+1) == '\'') {
                char mark = sql.charAt(i+2);
                char close = switch (mark) { case '[' -> ']'; case '(' -> ')'; case '{' -> '}'; case '<' -> '>'; default -> mark; };
                int next = sql.indexOf(close + "'",i+3);
                if (next < 0) throw new SQLException("SQL 引号未闭合");
                i = next+2;
                continue;
            }
            if (c == '\'' || c == '"' || ((mysql || sqlite || hive || clickhouse || dolphin) && c == 96)
                    || ((tsql || sqlite) && c == '[')) {
                char close = c == '[' ? ']' : c;
                boolean escaped = clickhouse || ((mysql || hive || backslash) && (c == '\'' || c == '"'));
                if (body != null && c == '\'') body.quoted();
                int from = i+1;
                boolean closed = false;
                for (i++; i < sql.length();) {
                    char q = sql.charAt(i++);
                    if (escaped && q == '\\') { i++; continue; }
                    if (q == close) {
                        if (i < sql.length() && sql.charAt(i)==close) { i++; continue; }
                        closed = true;
                        break;
                    }
                }
                if (!closed) throw new SQLException("SQL 引号未闭合");
                // Quoted Hive function names are still callable. Keep a
                // column named e.g. `reflect` readable when it isn't a call.
                if (hive && restricted && c == 96)
                    unsafeFunction = Hive.unsafe(sql.substring(from,i-1).toUpperCase(Locale.ROOT));
                backslash = false;
                continue;
            }
            if (c == '$' && (pg || clickhouse || engine.equals("h2"))) {
                int eq = sql.indexOf('$', i+1);
                if (eq > i && eq-i < 128 && sql.substring(i+1,eq).matches("(?:[\\p{L}_][\\p{L}\\p{N}_]*)?")) {
                    if (body != null) body.quoted();
                    String token = sql.substring(i,eq+1);
                    int close = sql.indexOf(token,eq+1);
                    if (close < 0) throw new SQLException("SQL 引号未闭合");
                    i = close + token.length();
                    continue;
                }
            }
            backslash = false;
            // The SQL Server plan path must distinguish JDBC markers from
            // '?' within literals, comments, and delimited identifiers.
            if (c == '?' && explain && tsql) {
                if (planMarkers == null) planMarkers = new ArrayList<>();
                if (planMarkers.size() >= 2100) throw new SQLException("SQL Server 计划最多支持 2100 个参数");
                planMarkers.add(i);
            }
            if (c == '(') depth++;
            if (c == ')') depth--;
            if (!Character.isLetter(c) && c != '_') { i++; continue; }
            int start = i++;
            // PostgreSQL permits $ inside an unquoted identifier. Treating
            // such a suffix as a dollar quote could hide a real delimiter.
            while (i<sql.length() && (Character.isLetterOrDigit(sql.charAt(i)) || sql.charAt(i)=='_'
                    || pg && sql.charAt(i)=='$')) i++;
            String word = sql.substring(start,i).toUpperCase(Locale.ROOT);
            // ORDER is reserved in PostgreSQL. Ignore subqueries, window
            // functions, quoted identifiers, strings and comments.
            if (depth == 0 && word.equals("ORDER")) ordered = true;
            backslash = pg && word.equals("E");
            if (restricted) {
                // EXPLAIN [AS name] FOR writes plan rows on DM8. The plain
                // EXPLAIN form returns plan text without modifying the DB.
                if (dmExplain && !PLAN.contains(word))
                    throw new SQLException("达梦 EXPLAIN FOR 需要写入计划表，只读连接请使用 EXPLAIN","25006");
                dmExplain = engine.equals("dm") && first == null && word.equals("EXPLAIN");
                afterFetch = word.equals("FETCH");
                if (first == null && (tsql || plsql || engine.equals("db2"))
                        && (word.equals("BEGIN") || word.equals("DECLARE"))) throw denied();
                if (hive && Hive.unsafe(word)) throw denied();
                if ((mysql || hive || clickhouse || dolphin) && first == null && word.equals("SHOW")) show = ShowPrefix.SHOW;
                else if ((tidb || olap) && first == null && word.equals("ADMIN")) show = ShowPrefix.ADMIN;
                else if (prefix != ShowPrefix.NONE) show = prefix.next(word,engine,olap,tidb);
                else if (WRITE.contains(word)) {
                    if (first != null && word.equals("REPLACE")) expectParen = true;
                    else if (fetch && word.equals("NEXT")) expectCount = true;
                    else throw denied();
                }
            }
            if (first == null) {
                // SQL*Plus commands never reach Statement.execute. Match an
                // entire command after comments, never a prefix of a script.
                if (engine.equals("oracle") && !restricted && !batch) {
                    String command = sql.substring(start);
                    if (word.equals("SET") && OracleScript.OUTPUT.matcher(command).matches())
                        return new Parsed(command,"SERVEROUTPUT",null,false);
                    if (oracleAutoCommit && word.equals("COMMIT") && command.matches("(?i)COMMIT\\s*;?"))
                        return new Parsed(command,"COMMIT",null,false);
                }
                first = word;
            }
            if (body != null) body.word(word);
            if (compound != null) compound.word(word);
            if (first.equals("SET") && (word.equals("AUTOCOMMIT") || word.equals("TRANSACTION")
                    || word.equals("IMPLICIT_TRANSACTIONS")))
                throw new SQLException("请使用面板事务按钮管理事务");
        }
        if (expectParen || expectCount || show.incomplete()) throw denied();
        if (first == null) throw new SQLException("请输入 SQL 语句");
        if (body != null) body.validate();
        if (TX.contains(first) && !(body != null && body.oracleBlock() && body.finished())
                && !(compound != null && compound.complete()))
            throw new SQLException("请使用面板事务按钮管理事务");
        if (readOnly && !READ.contains(first) && !((tidb || olap) && first.equals("ADMIN")))
            throw new SQLException("当前连接为只读模式", "25006");
        if (explain && !PLAN.contains(first)) throw new SQLException("执行计划仅支持查询语句");
        if (batch && !BATCH.contains(first)) throw new SQLException("批量执行仅支持参数化 DML 语句");
        String statement = end < 0 ? sql : sql.substring(0,end).stripTrailing();
        return new Parsed(compound == null ? statement : compound.finish(statement),first,planMarkers,ordered);
    }

    private static SQLException denied() {
        return new SQLException("只读或执行计划模式不允许写操作", "25006");
    }

    // Recognize a display command only at the start of a statement. OLAP
    // servers use DDL and DML verbs in read-only inspection commands. Keep
    // checking the rest of the SQL, even after a complete SHOW prefix.
    private enum ShowPrefix {
        NONE, SHOW, CREATE, MATERIALIZED, ALTER, EXPECT_LOAD, AUTO, ADMIN, ADMIN_SHOW, REPLICA, CHECK, CHECKSUM;

        boolean incomplete() { return this != NONE && this != SHOW; }

        ShowPrefix next(String word, String engine, boolean olap, boolean tidb) throws SQLException {
            if (this == SHOW) {
                if (engine.equals("doris") && word.equals("AUTO")) return AUTO;
                if (word.equals("CREATE")) return CREATE;
                if (tidb && word.equals("ANALYZE")) return NONE;
                if (olap) {
                    switch (word) {
                        case "ALTER": return ALTER;
                        case "ROUTINE", "STREAM": return EXPECT_LOAD;
                        case "LOAD", "DELETE", "ANALYZE", "BACKUP": return NONE;
                    }
                }
                if (!WRITE.contains(word)) return NONE;
            } else if (this == CREATE) {
                if (SHOW_CREATE.contains(word)) return NONE;
                if ((tidb || engine.equals("mariadb")) && word.equals("SEQUENCE")) return NONE;
                if (engine.equals("mysql") || engine.equals("mariadb") || engine.equals("oceanbase")) {
                    switch (word) {
                        case "PROCEDURE", "FUNCTION", "TRIGGER", "EVENT": return NONE;
                    }
                }
                if (olap) {
                    switch (word) {
                        case "MATERIALIZED": return MATERIALIZED;
                        case "ROUTINE": return EXPECT_LOAD;
                        case "CATALOG", "FUNCTION": return NONE;
                    }
                }
            } else if (this == AUTO) {
                if (word.equals("ANALYZE")) return NONE;
            } else if (this == ADMIN) {
                if (word.equals("SHOW")) return ADMIN_SHOW;
                if (tidb && word.equals("CHECK")) return CHECK;
                if (tidb && word.equals("CHECKSUM")) return CHECKSUM;
            } else if (this == ADMIN_SHOW) {
                if (tidb && word.equals("DDL")) return NONE;
                if (olap && word.equals("REPLICA")) return REPLICA;
            } else if ((this == REPLICA && (word.equals("STATUS") || word.equals("DISTRIBUTION")))
                    || (this == CHECK && (word.equals("TABLE") || word.equals("INDEX")))
                    || (this == CHECKSUM && word.equals("TABLE"))
                    || (this == MATERIALIZED && word.equals("VIEW"))
                    || (this == ALTER && word.equals("TABLE"))
                    || (this == EXPECT_LOAD && word.equals("LOAD"))) return NONE;
            throw denied();
        }
    }

    // Only recognize bodies in dialects with an explicit compound-statement
    // grammar. This branch is unreachable in read-only, EXPLAIN or batch mode.
    private static final class Body {
        private final boolean mysql, sqlite, plsql, gauss, oracleAutoCommit;
        private boolean start = true, candidate, enabled, began, previousEnd;
        private boolean routine, afterAs, anonymous, afterBegin, definer, inPackage, memberBody;
        private int level;

        Body(boolean mysql, boolean sqlite, boolean plsql, boolean gauss, boolean oracleAutoCommit) {
            this.mysql = mysql;
            this.sqlite = sqlite;
            this.plsql = plsql;
            this.gauss = gauss;
            this.oracleAutoCommit = oracleAutoCommit;
        }

        // Gauss supports both dollar-quoted PostgreSQL functions and bare
        // PL/SQL blocks. A quoted routine body already has its own boundary.
        void quoted() {
            if (afterAs) { routine = false; afterAs = false; }
        }

        void word(String w) throws SQLException {
            if (start) {
                start = false;
                candidate = w.equals("CREATE");
                enabled = anonymous = (plsql || gauss) && (w.equals("BEGIN") || w.equals("DECLARE"));
            } else if (candidate) {
                if (sqlite && (w.equals("TEMP") || w.equals("TEMPORARY"))) return;
                if (!sqlite && (w.equals("OR") || w.equals("REPLACE"))) return;
                if (plsql && (w.equals("EDITIONABLE") || w.equals("NONEDITIONABLE"))) return;
                if (mysql && w.equals("DEFINER")) { definer = true; return; }
                if (definer && !Set.of("FUNCTION","PROCEDURE","TRIGGER","EVENT","VIEW").contains(w)) return;
                inPackage = plsql && w.equals("PACKAGE");
                enabled = w.equals("TRIGGER") || inPackage
                    || (!sqlite && (w.equals("FUNCTION") || w.equals("PROCEDURE")))
                    || (mysql && w.equals("EVENT"));
                if (gauss) { routine = enabled; enabled = false; }
                candidate = false;
            } else if (routine) {
                if (afterAs) {
                    enabled = true;
                    routine = afterAs = false;
                } else {
                    afterAs = w.equals("AS") || w.equals("IS");
                }
            }
            if (!enabled) return;
            if (anonymous && ((!oracleAutoCommit && (w.equals("COMMIT") || w.equals("ROLLBACK")))
                    || afterBegin && (w.equals("TRANSACTION") || w.equals("WORK")
                        || w.equals("ISOLATION") || w.equals("READ") || w.equals("DEFERRABLE"))))
                throw new SQLException("请使用面板事务按钮管理事务");
            afterBegin = false;
            if (previousEnd) {
                previousEnd = false;
                if (w.equals("CASE")) return;
                if (!sqlite && (w.equals("IF") || w.equals("LOOP") || w.equals("WHILE") || w.equals("REPEAT"))) {
                    level++;
                    return;
                }
            }
            if (inPackage && level == 0 && (w.equals("FUNCTION") || w.equals("PROCEDURE"))) memberBody = true;
            if (inPackage && w.equals("END") && level == 0) began = true;
            if (w.equals("BEGIN")) { level++; began = afterBegin = true; }
            else if (began && w.equals("CASE")) level++;
            else if (w.equals("END") && level > 0) {
                level--;
                // Only the outer package terminator closes the statement.
                if (inPackage && level == 0 && memberBody) began = memberBody = false;
                previousEnd = true;
            }
        }

        boolean internal() throws SQLException {
            // BEGIN; starts a transaction on Gauss. It cannot open a
            // procedural block containing more editor statements.
            if (anonymous && afterBegin) throw new SQLException("请使用面板事务按钮管理事务");
            previousEnd = afterBegin = false;
            return enabled && (level > 0 || ((plsql || gauss) && !began));
        }

        void validate() throws SQLException {
            if (level != 0 || anonymous && !finished())
                throw new SQLException("SQL 代码块缺少匹配的 BEGIN 或 END");
        }

        boolean oracleBlock() { return enabled && (plsql || gauss); }
        boolean finished() { return began && level == 0; }
    }

    // Drop the precision, keeping qualifiers such as WITH TIME ZONE and
    // UNSIGNED. Do not truncate unknown compound/vendor-specific names.
    static String baseType(String name) {
        String type = name.strip().toUpperCase(Locale.ROOT);
        if (type.startsWith("NULLABLE(") && type.endsWith(")"))
            type = type.substring(9,type.length()-1).strip();
        int start = type.indexOf('(');
        if (start <= 0) return type;
        int end = type.indexOf(')',start+1);
        if (end < 0) return type;
        String suffix = type.substring(end+1).strip();
        return type.substring(0,start).stripTrailing() + (suffix.isEmpty() ? "" : " " + suffix);
    }

    static void bind(PreparedStatement stmt, String[] values, String[] types, String engine) throws SQLException {
        if (types.length != 0 && types.length != values.length)
            throw new SQLException("字段类型与参数数量不一致");
        for (int i=0; i<values.length; i++) {
            String type = types.length == 0 ? "" : types[i];
            String value = values[i];
            try {
                set(stmt,i+1,type,value,engine);
            } catch (IllegalArgumentException | DateTimeException bad) {
                throw new SQLException("第 " + (i+1) + " 个参数与字段类型 " + type + " 不匹配", "22018");
            }
        }
    }

    private static void set(PreparedStatement stmt, int i, String type, String value, String engine)
            throws SQLException {
        if (engine.equals("postgresql") && Postgres.bind(stmt,i,type,value)) return;
        if ((engine.equals("gaussdb") || engine.equals("opengauss"))
                && GaussDB.bind(stmt,i,type,value,engine.equals("opengauss"))) return;
        if (value == null) {
            int code;
            try { code = JDBCType.valueOf(type).getVendorTypeNumber(); }
            catch (IllegalArgumentException e) { code = Types.NULL; }
            stmt.setNull(i,code);
            return;
        }
        switch (type) {
            case "INTEGER", "INT", "INT2", "INT4", "INT8", "SMALLINT", "TINYINT", "MEDIUMINT",
                 "BIGINT", "INT16", "INT32", "INT64", "SERIAL", "BIGSERIAL" ->
                stmt.setLong(i,Long.parseLong(value));
            case "NUMERIC", "DECIMAL", "NUMBER", "MONEY", "BIGINT UNSIGNED", "INTEGER UNSIGNED",
                 "DEC", "FIXED", "DECIMALV2", "DECIMALV3", "LARGEINT", "MEDIUMINT UNSIGNED",
                 "INT UNSIGNED", "SMALLINT UNSIGNED", "TINYINT UNSIGNED", "UINT8", "UINT16",
                 "UINT32", "UINT64", "UINT128", "UINT256", "INT128", "INT256", "DECFLOAT" ->
                stmt.setBigDecimal(i,new BigDecimal(value));
            case "FLOAT", "REAL", "DOUBLE", "DOUBLE PRECISION", "FLOAT4", "FLOAT8", "FLOAT32", "FLOAT64" ->
                stmt.setDouble(i,Double.parseDouble(value));
            case "BOOL", "BIT", "BOOLEAN" -> {
                switch (value.toLowerCase(Locale.ROOT)) {
                    case "true","t","yes","1" -> stmt.setBoolean(i,true);
                    case "false","f","no","0" -> stmt.setBoolean(i,false);
                    default -> throw new IllegalArgumentException();
                }
            }
            case "BLOB","BINARY","VARBINARY","BINARY VARYING","LONGVARBINARY","BYTEA",
                 "RAW","LONG RAW","IMAGE","TINYBLOB","MEDIUMBLOB","LONGBLOB","BINARY LARGE OBJECT" -> {
                if (!(value.startsWith("0x") || value.startsWith("0X"))) throw new IllegalArgumentException();
                stmt.setBytes(i,HexFormat.of().parseHex(value.substring(2)));
            }
            case "DATE", "DATEV2" -> {
                if (engine.equals("sqlite")) stmt.setString(i,value);
                else stmt.setDate(i, java.sql.Date.valueOf(LocalDate.parse(value)));
            }
            case "TIME", "TIME WITHOUT TIME ZONE" -> {
                if (engine.equals("sqlite")) stmt.setString(i,value);
                else stmt.setObject(i, LocalTime.parse(value));
            }
            case "TIMESTAMP", "DATETIME", "DATETIME2", "DATETIMEV2", "TIMESTAMP WITHOUT TIME ZONE" -> {
                if (engine.equals("sqlite")) stmt.setString(i,value);
                else {
                    // Timestamp.valueOf(String) silently moves invalid dates
                    // (e.g. 2025-02-29) into the following month. In openGauss
                    // A mode a DATE declaration is reported as TIMESTAMP.
                    LocalDateTime dateTime = value.length() == 10
                        ? LocalDate.parse(value).atStartOfDay() : LocalDateTime.parse(value.replace(' ','T'));
                    if (engine.equals("h2") || engine.equals("dm")) stmt.setObject(i,dateTime);
                    else stmt.setTimestamp(i,Timestamp.valueOf(dateTime));
                }
            }
            case "TIMESTAMP WITH TIME ZONE", "TIMESTAMPTZ", "DATETIMEOFFSET" -> {
                if (engine.equals("sqlite")) stmt.setString(i,value);
                else stmt.setObject(i,OffsetDateTime.parse(normalizeOffset(value).replace(' ','T')));
            }
            case "TIME WITH TIME ZONE", "TIMETZ" -> {
                if (engine.equals("sqlite")) stmt.setString(i,value);
                else stmt.setObject(i,OffsetTime.parse(normalizeOffset(value)));
            }
            case "UUID" -> stmt.setObject(i,UUID.fromString(value));
            case "JSON","JSONB" -> {
                if (DbSession.isPg(engine)) stmt.setObject(i,value,Types.OTHER);
                // H2 binds VARCHAR as a JSON string, escaping an object into
                // a quoted string. UTF-8 bytes instead preserve the JSON value.
                else if (engine.equals("h2")) stmt.setBytes(i,value.getBytes(StandardCharsets.UTF_8));
                else stmt.setString(i,value);
            }
            default -> stmt.setString(i,value);
        }
    }

    static String normalizeOffset(String value) {
        if (value.endsWith(" Z")) return value.substring(0,value.length()-1).stripTrailing()+"Z";
        int sign = Math.max(value.lastIndexOf('+'),value.lastIndexOf('-'));
        if (sign < 5) return value;
        // Some JDBC drivers format a numeric offset as +08, +0830 or " +08:30".
        String zone = value.substring(sign);
        if (zone.length() == 3) zone += ":00";
        if (zone.length() == 5) zone = zone.substring(0,3) + ":" + zone.substring(3);
        return value.substring(0,sign).stripTrailing() + zone;
    }
}
