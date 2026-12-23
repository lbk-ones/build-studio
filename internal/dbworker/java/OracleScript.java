import java.sql.*;
import java.util.Locale;
import java.util.regex.*;

// SQL*Plus client directives are scoped to one physical Oracle session.
// No output calls are made unless this connection explicitly enables them.
final class OracleScript {
    static final Pattern OUTPUT = Pattern.compile(
        "(?i)SET\\s+SERVEROUTPUT\\s+(ON|OFF)(?:\\s+SIZE\\s+(UNLIMITED|\\d{1,7}))?\\s*;?");
    private int size;

    private static final String NAME = "(\"(?:[^\"]|\"\")++\"|[\\p{L}_][\\p{L}\\p{N}_$#]*)";
    private static final Pattern HEADER = Pattern.compile(
        "(?i)\\bCREATE\\s+(?:OR\\s+REPLACE\\s+)?(?:(?:NON)?EDITIONABLE\\s+)?"
        + "(FUNCTION|PROCEDURE|TRIGGER|PACKAGE(?:\\s+BODY)?|TYPE(?:\\s+BODY)?)\\s+"
        + "(?:"+NAME+"\\s*\\.\\s*)?"+NAME);

    private static String identifier(String value) {
        return value.startsWith("\"") ? value.substring(1,value.length()-1).replace("\"\"","\"")
            : value.toUpperCase(Locale.ROOT);
    }

    // Oracle can return success plus ORA-17110 for an INVALID routine.
    // Report only errors for the object in this statement, not stale errors
    // from other routines in the schema.
    static void compilation(DbSession db, Operation op, Request req, String sql, SQLWarning warning, Reply out)
            throws SQLException {
        if (warning.getErrorCode() != 17110 && warning.getErrorCode() != 24344) return;
        out.message = "Oracle 返回编译警告，请检查 USER_ERRORS";
        Matcher header = HEADER.matcher(sql);
        if (!header.find()) return;
        String type = header.group(1).toUpperCase(Locale.ROOT).replaceAll("\\s+"," ");
        String schema = header.group(2) == null ? db.schema : identifier(header.group(2));
        String name = identifier(header.group(3));
        StringBuilder errors = new StringBuilder();
        new Metadata(db,op,req).select("SELECT line,position,text FROM all_errors "+
            "WHERE owner=? AND name=? AND type=? AND attribute='ERROR' ORDER BY sequence", rs -> {
                errors.append("\n第 ").append(rs.getInt(1)).append(" 行，第 ").append(rs.getInt(2))
                    .append(" 列：").append(rs.getString(3));
                return errors.length() < 3200;
            },schema,name,type);
        if (!errors.isEmpty()) throw new SQLException(name+" 编译失败，已保存为无效对象"+errors,"42000",24344);
    }

    Reply command(Connection conn, Operation op, SqlText.Parsed parsed) throws SQLException {
        Reply out = new Reply();
        if (parsed.verb().equals("COMMIT")) {
            // Only recognized with JDBC autocommit on. Do not call commit()
            // or change the state of a transaction managed by the panel.
            out.message = "当前连接已自动提交";
            return out;
        }
        Matcher command = OUTPUT.matcher(parsed.sql());
        if (!command.matches()) throw new SQLException("请使用 SET SERVEROUTPUT ON 或 OFF");
        int limit = 0;
        if (command.group(1).equalsIgnoreCase("ON")) {
            String value = command.group(2);
            limit = value == null || value.equalsIgnoreCase("UNLIMITED") ? 1_000_000 : Integer.parseInt(value);
            if (limit < 2000 || limit > 1_000_000)
                throw new SQLException("SERVEROUTPUT 缓冲区大小应为 2000 到 1000000 字节");
        }
        configure(conn,op,limit);
        out.message = limit == 0 ? "已关闭 DBMS_OUTPUT" : "已开启 DBMS_OUTPUT，缓冲区 "+limit+" 字节";
        return out;
    }

    private void configure(Connection conn, Operation op, int limit) throws SQLException {
        String sql = limit == 0 ? "BEGIN SYS.DBMS_OUTPUT.DISABLE; END;"
                : "BEGIN SYS.DBMS_OUTPUT.DISABLE; SYS.DBMS_OUTPUT.ENABLE(?); END;";
        try (CallableStatement stmt = conn.prepareCall(sql)) {
            op.watch(stmt);
            if (limit != 0) stmt.setInt(1,limit);
            stmt.execute();
            size = limit;
        }
    }

    void readOutput(Connection conn, Operation op, Reply out) throws SQLException {
        if (size == 0) return;
        StringBuilder text = new StringBuilder();
        try (CallableStatement stmt = conn.prepareCall("BEGIN SYS.DBMS_OUTPUT.GET_LINE(?,?); END;")) {
            op.watch(stmt);
            stmt.registerOutParameter(1,Types.VARCHAR);
            stmt.registerOutParameter(2,Types.INTEGER);
            // Bound both round trips and escaped response size. Clear the
            // remainder before the next statement, never relabel stale lines.
            for (int i=0; ; i++) {
                op.check();
                stmt.execute();
                if (stmt.getInt(2) != 0) break;
                String line = stmt.getString(1);
                if (i == 256 || text.length() + (line == null ? 0 : line.length()) > 256*1024) {
                    configure(conn,op,size);
                    text.append("… DBMS_OUTPUT 已截断");
                    break;
                }
                if (line != null) text.append(line);
                text.append('\n');
            }
        } catch (SQLException failed) {
            op.check();
            // A diagnostic read failure must not suggest retrying committed DML.
            size = 0;
            text.append("语句已执行，读取 DBMS_OUTPUT 失败，请重新启用输出");
        }
        if (!text.isEmpty()) out.message = (out.message == null ? "" : out.message+"\n")+text.toString().stripTrailing();
    }
}
