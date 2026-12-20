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

    record Parsed(String sql, String verb) {}

    static Parsed single(String raw, String engine, boolean mysql, boolean readOnly, boolean explain, boolean batch)
            throws SQLException {
        String sql = raw.strip();
        if (sql.isEmpty() || sql.indexOf(0) >= 0) throw new SQLException("请输入有效的 SQL 语句");
        boolean pg = DbSession.isPg(engine);
        boolean tsql = engine.equals("sqlserver");
        boolean sqlite = engine.equals("sqlite");
        boolean plsql = engine.equals("oracle") || engine.equals("dm");
        Body body = null;
        if (!readOnly && !explain && !batch && (mysql || sqlite || plsql))
            body = new Body(mysql,sqlite,plsql);
        String first = null;
        boolean restricted = readOnly || explain;
        boolean afterFetch = false, afterShow = false;
        boolean expectParen = false, expectCount = false, expectObject = false;
        int end = -1;
        boolean backslash = false;
        for (int i=0; i<sql.length();) {
            char c = sql.charAt(i);
            if (Character.isWhitespace(c)) { i++; continue; }
            if ((sql.startsWith("--",i) && (!mysql || i+2 == sql.length() || Character.isWhitespace(sql.charAt(i+2))))
                    || (mysql && c == '#')) {
                int newline = i;
                while (newline < sql.length() && "\n\r".indexOf(sql.charAt(newline)) < 0) newline++;
                i = newline;
                continue;
            }
            if (sql.startsWith("/*",i)) {
                if (sql.startsWith("/*!",i) || sql.startsWith("/*M!",i))
                    throw new SQLException("不支持可执行的 SQL 条件注释");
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
            if (expectObject && !Character.isLetter(c)) throw denied();
            expectParen = expectCount = false;
            boolean fetch = afterFetch, show = afterShow;
            afterFetch = afterShow = false;
            if (c == ';') {
                if (body == null || !body.internal()) end = body != null && body.oracleBlock() ? i+1 : i;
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
            if (c == '\'' || c == '"' || ((mysql || sqlite || engine.equals("clickhouse")) && c == 96)
                    || ((tsql || sqlite) && c == '[')) {
                char close = c == '[' ? ']' : c;
                boolean escaped = (mysql || backslash) && (c == '\'' || c == '"');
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
                backslash = false;
                continue;
            }
            if (c == '$' && (pg || engine.equals("h2"))) {
                int eq = sql.indexOf('$', i+1);
                if (eq > i && eq-i < 128 && sql.substring(i+1,eq).matches("[A-Za-z_0-9]*")) {
                    String token = sql.substring(i,eq+1);
                    int close = sql.indexOf(token,eq+1);
                    if (close < 0) throw new SQLException("SQL 引号未闭合");
                    i = close + token.length();
                    continue;
                }
            }
            backslash = false;
            if (!Character.isLetter(c) && c != '_') { i++; continue; }
            int start = i++;
            while (i<sql.length() && (Character.isLetterOrDigit(sql.charAt(i)) || sql.charAt(i)=='_')) i++;
            String word = sql.substring(start,i).toUpperCase(Locale.ROOT);
            backslash = pg && word.equals("E");
            if (restricted) {
                if (expectObject && !SHOW_CREATE.contains(word)) throw denied();
                expectObject = false;
                afterShow = mysql && first == null && word.equals("SHOW");
                afterFetch = word.equals("FETCH");
                if (WRITE.contains(word)) {
                    if (first != null && word.equals("REPLACE")) expectParen = true;
                    else if (fetch && word.equals("NEXT")) expectCount = true;
                    else if (show && word.equals("CREATE")) expectObject = true;
                    else throw denied();
                }
            }
            if (first == null) first = word;
            if (body != null) body.word(word);
            if (first.equals("SET") && (word.equals("AUTOCOMMIT") || word.equals("TRANSACTION")
                    || word.equals("IMPLICIT_TRANSACTIONS")))
                throw new SQLException("请使用面板事务按钮管理事务");
        }
        if (expectParen || expectCount || expectObject) throw denied();
        if (first == null) throw new SQLException("请输入 SQL 语句");
        if (TX.contains(first) && !(body != null && body.oracleBlock() && body.finished()))
            throw new SQLException("请使用面板事务按钮管理事务");
        if (readOnly && !READ.contains(first)) throw new SQLException("当前连接为只读模式", "25006");
        if (explain && !PLAN.contains(first)) throw new SQLException("执行计划仅支持查询语句");
        if (batch && !BATCH.contains(first)) throw new SQLException("批量执行仅支持参数化 DML 语句");
        return new Parsed(end < 0 ? sql : sql.substring(0,end).stripTrailing(),first);
    }

    private static SQLException denied() {
        return new SQLException("只读或执行计划模式不允许写操作", "25006");
    }

    // Only recognize bodies in dialects with an explicit compound-statement
    // grammar. This branch is unreachable in read-only, EXPLAIN or batch mode.
    private static final class Body {
        private final boolean mysql, sqlite, plsql;
        private boolean start = true, candidate, enabled, began, previousEnd;
        private int level;

        Body(boolean mysql, boolean sqlite, boolean plsql) {
            this.mysql = mysql;
            this.sqlite = sqlite;
            this.plsql = plsql;
        }

        void word(String w) {
            if (start) {
                start = false;
                candidate = w.equals("CREATE");
                enabled = plsql && (w.equals("BEGIN") || w.equals("DECLARE"));
            } else if (candidate) {
                if (sqlite && (w.equals("TEMP") || w.equals("TEMPORARY"))) return;
                if (!sqlite && (w.equals("OR") || w.equals("REPLACE"))) return;
                if (plsql && (w.equals("EDITIONABLE") || w.equals("NONEDITIONABLE"))) return;
                enabled = w.equals("TRIGGER")
                    || (!sqlite && (w.equals("FUNCTION") || w.equals("PROCEDURE")))
                    || (mysql && w.equals("EVENT"));
                candidate = false;
            }
            if (!enabled) return;
            if (previousEnd) {
                previousEnd = false;
                if (w.equals("CASE")) return;
                if (!sqlite && (w.equals("IF") || w.equals("LOOP") || w.equals("WHILE") || w.equals("REPEAT"))) {
                    level++;
                    return;
                }
            }
            if (w.equals("BEGIN")) { level++; began = true; }
            else if (began && w.equals("CASE")) level++;
            else if (w.equals("END") && level > 0) { level--; previousEnd = true; }
        }

        boolean internal() {
            previousEnd = false;
            return enabled && (level > 0 || (plsql && !began));
        }

        boolean oracleBlock() { return enabled && plsql; }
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
                    if (engine.equals("h2")) stmt.setObject(i,dateTime);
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

    private static String normalizeOffset(String value) {
        int sign = Math.max(value.lastIndexOf('+'),value.lastIndexOf('-'));
        if (sign < 5) return value;
        // Some JDBC drivers format a numeric offset as +08, +0830 or " +08:30".
        String zone = value.substring(sign);
        if (zone.length() == 3) zone += ":00";
        if (zone.length() == 5) zone = zone.substring(0,3) + ":" + zone.substring(3);
        return value.substring(0,sign).stripTrailing() + zone;
    }
}
