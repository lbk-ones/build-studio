import java.sql.*;
import java.util.*;

// DM8 returns plain EXPLAIN text on the vendor Statement. Its JDBC update
// count is zero and neither the connection nor the statement has warnings.
// EXPLAIN FOR, in contrast, supplies a regular ResultSet handled by Cursor.
final class DamengPlan implements PageSource {
    private final Iterator<String> lines;
    private final Column column = new Column();

    DamengPlan(Statement stmt) throws SQLException {
        String text;
        try {
            // The worker is compiled without third-party classes. Only use
            // the public driver type and a fixed, parameterless method.
            Class<?> type = Class.forName("dm.jdbc.driver.DmdbStatement");
            Object nativeStmt = type.isInstance(stmt) ? stmt : stmt.unwrap(type);
            text = (String)type.getMethod("getExplain").invoke(nativeStmt);
        } catch (ReflectiveOperationException | ClassCastException unsupported) {
            throw new SQLFeatureNotSupportedException("达梦驱动不支持读取文本执行计划，请尝试 EXPLAIN FOR","0A000");
        }
        if (text == null || text.isBlank()) throw new SQLException("达梦未返回执行计划，请核对语句及权限");
        if (text.length() > Wire.JSON_BUDGET) throw new SQLException("达梦执行计划过大，请缩小查询范围");
        column.name = "PLAN";
        column.type = "VARCHAR";
        column.jdbcType = Types.VARCHAR;
        lines = text.lines().dropWhile(String::isBlank).iterator();
    }

    @Override public Reply page(Operation op, int limit) throws SQLException {
        Reply out = new Reply();
        out.columns.add(column);
        int budget = Wire.JSON_BUDGET - column.jsonBytes();
        // Retain the indentation and never re-execute the query to page.
        while (out.rows.size() < limit && lines.hasNext()) {
            op.check();
            String line = lines.next();
            if (line.getBytes(java.nio.charset.StandardCharsets.UTF_8).length > 65536)
                throw new SQLException("达梦执行计划单行超过 64 KiB，请使用 EXPLAIN FOR 查看结构化计划");
            budget -= Wire.jsonBytes(line) + 6;
            out.rows.add(new String[]{line});
            if (budget < 6 * 65536 + 8) break;
        }
        out.more = lines.hasNext();
        return out;
    }

    // The JDBC statement was closed immediately after extracting the plan.
    @Override public void close() {}
}
