import java.sql.*;
import java.util.*;

// Materialize a bounded plan before restoring SHOWPLAN_XML or rolling
// back the temporary rows in Oracle's and Db2's execution plan tables.
final class EnterprisePlan {
    private static Reply materialize(Statement stmt, ResultSet rs, Operation op, Request req) throws Exception {
        try (Cursor cursor = new Cursor(stmt,rs,false)) {
            Reply out = cursor.page(op,req.limit);
            if (out.rows.isEmpty()) throw new SQLException("未找到当前语句的执行计划，请核对计划表配置和访问权限");
            if (out.more) {
                out.more = false;
                out.truncated = true;
                out.message = "执行计划超过单页限制，仅展示前 " + out.rows.size() + " 行。";
            }
            return out;
        }
    }

    static Reply sqlServer(DbSession db, Operation op, Request req, SqlText.Parsed parsed) throws Exception {
        String sql = sqlServerSQL(parsed,req.params.length,req.types);
        try (Statement toggle = db.conn.createStatement()) {
            op.watch(toggle);
            toggle.execute("SET SHOWPLAN_XML ON");
            try (Statement stmt = db.conn.createStatement()) {
                op.watch(stmt);
                boolean result = op.execute(() -> stmt.execute(sql));
                while (!result && stmt.getUpdateCount() != -1) {
                    op.check();
                    result = stmt.getMoreResults();
                }
                if (!result) throw new SQLException("SQL Server 未返回执行计划，请检查 SHOWPLAN 权限");
                Reply plan = materialize(stmt,stmt.getResultSet(),op,req);
                if (plan.rows.get(0)[0]==null || !plan.rows.get(0)[0].contains("ShowPlanXML"))
                    throw new SQLException("SQL Server 未返回有效的 SHOWPLAN_XML");
                if (req.params.length!=0)
                    plan.message = Objects.toString(plan.message,"")
                        + "SQL Server 按参数类型和局部变量估算计划，未应用具体参数值，实际计划可能不同。";
                return plan;
            } finally {
                try {
                    toggle.execute("SET SHOWPLAN_XML OFF");
                } catch (SQLException failed) {
                    // Never leave the session in a state where a subsequent
                    // write can report success while only compiling a plan.
                    throw disconnected(db.conn,failed);
                }
            }
        }
    }

    // PreparedStatement is sent via an RPC. Under SET SHOWPLAN_XML that
    // call may only produce an update count. Use uninitialized local
    // variables of fixed types instead. No parameter data is interpolated.
    static String sqlServerSQL(SqlText.Parsed parsed, int count, String[] types) throws SQLException {
        List<Integer> markers = parsed.planMarkers();
        if (count != (markers==null ? 0 : markers.size()) || types.length!=0 && types.length!=count)
            throw new SQLException("SQL Server 执行计划的占位符、参数和类型数量不匹配","07001");
        if (count==0) return parsed.sql();
        String sql = parsed.sql();
        String lower = sql.toLowerCase(Locale.ROOT);
        String prefix = "@agent_";
        while (lower.contains(prefix)) {
            prefix = "@agent" + Long.toUnsignedString(UUID.randomUUID().getMostSignificantBits(),16) + "_";
        }
        StringJoiner declare = new StringJoiner(", ", "DECLARE ", ";\n");
        StringBuilder query = new StringBuilder(sql.length());
        int pos = 0;
        for (int i=0; i<count; i++) {
            String type = types.length==0 ? "" : types[i];
            String declared = switch (type) {
                case "BIT","BIGINT","SMALLINT","TINYINT","INT","INTEGER","MONEY","SMALLMONEY",
                     "FLOAT","REAL","DATETIME","SMALLDATETIME","DATETIME2","DATETIMEOFFSET","DATE",
                     "TIME","UNIQUEIDENTIFIER","XML" -> type;
                case "BOOL","BOOLEAN" -> "BIT";
                case "NUMERIC","DECIMAL","DEC" -> "DECIMAL(38,10)";
                case "BINARY","VARBINARY","IMAGE" -> "VARBINARY(MAX)";
                case "VARCHAR","CHAR","TEXT" -> "VARCHAR(8000)";
                case "","NVARCHAR","NCHAR","NTEXT" -> "NVARCHAR(4000)";
                default -> throw new SQLException("SQL Server 执行计划不支持第 " + (i+1) + " 个参数的类型","0A000");
            };
            String name = prefix + i;
            declare.add(name + " " + declared);
            int marker = markers.get(i);
            query.append(sql,pos,marker).append(' ').append(name).append(' ');
            pos = marker+1;
        }
        return declare + query.append(sql,pos,sql.length()).toString();
    }

    static Reply explain(DbSession db, Operation op, Request req, String sql) throws Exception {
        boolean oracle = db.engine.equals("oracle");
        if (db.readOnly)
            throw new SQLException((oracle ? "Oracle PLAN_TABLE" : "Db2 EXPLAIN 表")
                + "需要写入权限，请使用已授权的可写会话查看执行计划","25006");
        Connection conn = db.conn;
        String source = oracle ? "" : db2Schema(db,op);
        boolean own = conn.getAutoCommit();
        if (own) conn.setAutoCommit(false);
        Savepoint before = null;
        try {
            // A full ROLLBACK closes unrelated, holdable Db2 result sets
            // even when they predate the plan's private transaction.
            if (!own || !oracle) before = conn.setSavepoint();
            String id = "AG" + Long.toUnsignedString(UUID.randomUUID().getMostSignificantBits(),16);
            String command = "EXPLAIN PLAN SET " + (oracle ? "STATEMENT_ID" : "QUERYTAG")
                + " = '" + id + "' FOR " + sql;
            try (PreparedStatement stmt = conn.prepareStatement(command)) {
                op.watch(stmt);
                SqlText.bind(stmt,req.params,req.types,db.engine);
                op.execute(stmt::execute);
            }
            String query = oracle ? "SELECT PLAN_TABLE_OUTPUT FROM TABLE(DBMS_XPLAN.DISPLAY('PLAN_TABLE',?))"
                : db2Query(source);
            try (PreparedStatement stmt = conn.prepareStatement(query)) {
                op.watch(stmt);
                stmt.setString(1,id);
                return materialize(stmt,op.execute(stmt::executeQuery),op,req);
            }
        } finally {
            try {
                if (before!=null) {
                    conn.rollback(before);
                    // Oracle does not expose RELEASE SAVEPOINT via JDBC.
                    if (!oracle) conn.releaseSavepoint(before);
                } else if (own) conn.rollback();
                if (own) conn.setAutoCommit(true);
            } catch (SQLException failed) {
                if (own) throw disconnected(conn,failed);
                throw failed;
            }
        }
    }

    private static SQLException disconnected(Connection conn, SQLException failure) {
        try { conn.close(); } catch (SQLException close) { failure.addSuppressed(close); }
        return new SQLException("无法恢复执行计划前的会话状态，连接已关闭，请重新连接","08006",failure);
    }

    private static String db2Schema(DbSession db, Operation op) throws SQLException {
        // Dynamic SQL uses the session authorization ID, then SYSTOOLS.
        String sql = """
            SELECT TABSCHEMA FROM SYSCAT.TABLES
             WHERE TABSCHEMA IN (SESSION_USER,'SYSTOOLS')
               AND TABNAME IN ('EXPLAIN_INSTANCE','EXPLAIN_STATEMENT','EXPLAIN_OPERATOR')
             GROUP BY TABSCHEMA HAVING COUNT(*)=3
             ORDER BY CASE WHEN TABSCHEMA=SESSION_USER THEN 0 ELSE 1 END
            """;
        try (Statement stmt = db.conn.createStatement()) {
            op.watch(stmt);
            try (ResultSet rs = op.execute(() -> stmt.executeQuery(sql))) {
                if (rs.next()) return db.quote(rs.getString(1));
            }
        }
        throw new SQLException("未找到完整的 Db2 EXPLAIN 表。请联系管理员在当前用户模式或 SYSTOOLS 安装并授权。","42704");
    }

    private static String db2Query(String schema) {
        return """
            SELECT o.OPERATOR_ID, o.OPERATOR_TYPE, o.TOTAL_COST, o.CPU_COST, o.IO_COST
              FROM %1$s.EXPLAIN_STATEMENT s JOIN %1$s.EXPLAIN_OPERATOR o
                ON o.EXPLAIN_REQUESTER=s.EXPLAIN_REQUESTER AND o.EXPLAIN_TIME=s.EXPLAIN_TIME
               AND o.SOURCE_NAME=s.SOURCE_NAME AND o.SOURCE_SCHEMA=s.SOURCE_SCHEMA
               AND o.SOURCE_VERSION=s.SOURCE_VERSION AND o.EXPLAIN_LEVEL=s.EXPLAIN_LEVEL
               AND o.STMTNO=s.STMTNO AND o.SECTNO=s.SECTNO
             WHERE s.EXPLAIN_REQUESTER=SESSION_USER AND s.QUERYTAG=?
             ORDER BY o.OPERATOR_ID
            """.formatted(schema);
    }
}
