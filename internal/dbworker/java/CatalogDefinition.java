import java.sql.*;
import java.util.*;
import java.util.regex.*;

// These engines expose a native view body. Their object
// identifiers are local to the connected database, not cross-catalog names.
final class CatalogDefinition {
    static void checkContext(Metadata m) throws SQLException {
        if (!m.req.catalog.isEmpty() && !m.req.catalog.equals(m.db.catalog))
            throw new SQLException("请先连接目标数据库，再查看该对象的 DDL");
        if (m.schema.isEmpty()) throw new SQLException("请先指定对象所属的模式或所有者");
    }

    // On DM8 builds that reject GET_DDL in read-only sessions, ALL_VIEWS
    // contains just the SELECT. Keep the view's explicit output aliases.
    static String dmView(Metadata m) throws SQLException {
        checkContext(m);
        String body = m.scalar("SELECT text FROM all_views WHERE owner=? AND view_name=?",1,m.schema,m.req.table);
        if (body == null || body.isBlank()) throw new SQLException("未找到达梦视图定义，请检查模式和权限");
        StringJoiner columns = new StringJoiner(", ");
        m.select("SELECT column_name FROM all_tab_columns WHERE owner=? AND table_name=? ORDER BY column_id",
            row -> { columns.add(m.db.quote(row.getString(1))); return true; },m.schema,m.req.table);
        if (columns.length() == 0) throw new SQLException("未能读取达梦视图的列清单");
        return "CREATE VIEW " + m.db.qualified("",m.schema,m.req.table) + " (" + columns + ") AS\n" + body.strip();
    }

    static String kingbaseView(Metadata m) throws SQLException {
        boolean materialized = m.req.objectType.equalsIgnoreCase("MATERIALIZED VIEW");
        // A missing server function must not leave a user transaction in
        // failed state. Do not probe for alternate spellings after an error.
        Savepoint guard = null;
        if (m.db.transaction) {
            if (!m.db.conn.getMetaData().supportsSavepoints())
                throw new SQLException("当前连接不支持保存点，请在事务结束后查看金仓视图定义");
            guard = m.db.conn.setSavepoint();
        }
        String text;
        try {
            text = m.scalar("""
                SELECT sys_catalog.sys_get_viewdef(c.oid)
                  FROM sys_catalog.sys_class c
                  JOIN sys_catalog.sys_namespace n ON n.oid=c.relnamespace
                 WHERE n.nspname=? AND c.relname=? AND c.relkind=
                """ + (materialized ? "'m'" : "'v'"),1,m.schema,m.req.table);
        } catch (SQLException failed) {
            if (guard!=null) m.db.conn.rollback(guard);
            throw failed;
        } finally {
            if (guard!=null) m.db.conn.releaseSavepoint(guard);
        }
        return view(m,text,materialized);
    }

    // GET_DDL accepts 63-character parameters and can case-fold names.
    // Validate the returned header too, including any qualified owner.
    private static final String IDENTIFIER = "(\"(?:[^\"]|\"\"){1,126}\"|[\\p{L}_][\\p{L}\\p{N}_$#]*)";
    private static final Pattern TABLE = Pattern.compile(
        "(?i)^CREATE\\s+(?:(?:UNLOGGED|TEMPORARY|TEMP)\\s+)?TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?"
        + "(?:" + IDENTIFIER + "\\s*\\.\\s*)?" + IDENTIFIER + "(?=\\s|\\()");
    private static boolean matchesName(String token, String name) {
        if (token.startsWith("\"")) return token.substring(1,token.length()-1).replace("\"\"","\"").equals(name);
        return token.equalsIgnoreCase(name);
    }

    static String kingbaseTable(Metadata m) throws SQLException {
        // Optional extension failures can abort a transaction. Use JDBC for
        // tables in an open transaction and never change the search path.
        if (m.db.transaction || !m.schema.equals(m.db.schema) ||
                m.schema.length()>63 || m.req.table.length()>63) return null;
        String available = m.scalar("""
            SELECT e.extname
              FROM sys_catalog.sys_extension e
              JOIN sys_catalog.sys_namespace n ON n.nspname=current_schema()
              JOIN sys_catalog.sys_class c ON c.relnamespace=n.oid
             WHERE e.extname='dbms_metadata' AND n.nspname=? AND c.relname=? AND c.relkind IN ('r','p')
            """,1,m.schema,m.req.table);
        if (available==null) return null;
        String ddl = m.scalar("SELECT dbms_metadata.get_ddl('TABLE', ?, ?)",1,m.req.table,m.schema);
        if (ddl==null) return null;
        Matcher header = TABLE.matcher(ddl.stripLeading());
        if (!header.find() || header.group(1)!=null && !matchesName(header.group(1),m.schema)
                || !matchesName(header.group(2),m.req.table)) return null;
        return ddl;
    }

    static String gbaseView(Metadata m) throws SQLException {
        StringBuilder text = new StringBuilder();
        int[] next = {-1};
        m.select("""
            SELECT v.seqno,v.viewtext
              FROM systables t JOIN sysviews v ON v.tabid=t.tabid
             WHERE t.tabtype='V' AND t.owner=? AND t.tabname=?
             ORDER BY v.seqno
            """,rs -> {
            int position = rs.getInt(1);
            if (rs.wasNull() || position<0 || (next[0]<0 ? position>1 : position!=next[0]))
                throw new SQLException("GBase 8s 视图定义分段缺失或重复");
            next[0] = position+1;
            String part = rs.getString(2);
            if (part==null) throw new SQLException("GBase 8s 视图定义分段为空");
            if (part.length()>Wire.JSON_BUDGET-text.length()) throw new SQLException("DDL 超出传输限制");
            // CHAR(64) fragments can split tokens and string literals.
            // Never trim, pad or add a line break between fragments.
            text.append(part);
            return true;
        },m.schema,m.req.table);
        return view(m,text.toString(),false);
    }

    // Discover the schema and view identifiers without reading other users'
    // definitions. Only fixed column names can end up in the lookup SQL.
    static String oscarView(Metadata m) throws SQLException {
        Set<String> fields = new HashSet<>();
        try (Statement stmt = m.db.conn.createStatement()) {
            m.op.watch(stmt);
            try (ResultSet rs = stmt.executeQuery("SELECT * FROM V_SYS_VIEWS WHERE 1=0")) {
                ResultSetMetaData info = rs.getMetaData();
                for (int i=1; i<=info.getColumnCount(); i++)
                    fields.add(info.getColumnName(i).toUpperCase(Locale.ROOT));
            }
        }
        String schema = field(fields, "SCHEMANAME", "SCHEMA_NAME", "VIEW_SCHEMA", "VIEW_SCHEM", "TABLE_SCHEM", "OWNER");
        String name = field(fields, "VIEWNAME", "VIEW_NAME", "TABLE_NAME", "RELNAME");
        if (schema==null || name==null || !fields.contains("DEFINITION")) return null;
        String[] text = {null};
        m.select("SELECT DEFINITION FROM V_SYS_VIEWS WHERE " + schema + "=? AND " + name + "=?", rs -> {
            if (text[0]!=null) throw new SQLException("神通视图定义不唯一，请检查目标模式");
            text[0] = Objects.toString(rs.getString(1),"");
            return true;
        },m.schema,m.req.table);
        return view(m,text[0],false);
    }

    private static String field(Set<String> fields, String... allowed) {
        for (String name : allowed) if (fields.contains(name)) return name;
        return null;
    }

    private static final Pattern CREATE = Pattern.compile("(?i)CREATE\\b");

    private static boolean startsWithCreate(String text) {
        int pos=0;
        while (pos<text.length()) {
            if (Character.isWhitespace(text.charAt(pos))) pos++;
            else if (text.startsWith("--",pos)) {
                while (pos<text.length() && text.charAt(pos)!='\n' && text.charAt(pos)!='\r') pos++;
            } else if (text.startsWith("/*",pos)) {
                int end = text.indexOf("*/",pos+2);
                if (end<0) return false;
                pos = end+2;
            } else return CREATE.matcher(text).region(pos,text.length()).lookingAt();
        }
        return false;
    }

    private static String view(Metadata m, String text, boolean materialized) throws SQLException {
        if (text==null || text.isBlank()) return null;
        text = text.strip();
        if (startsWithCreate(text)) return text;
        return (materialized ? "CREATE MATERIALIZED VIEW " : "CREATE VIEW ")
            + m.db.qualified("",m.schema,m.req.table) + " AS\n" + text;
    }
}
