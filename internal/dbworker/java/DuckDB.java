import java.sql.*;
import java.util.*;

final class DuckDB {
    // The JDBC index rows have a null COLUMN_NAME even for ordinary
    // single-column indexes. Keep expression indexes intact.
    static void indexes(Metadata m, Map<String,DbIndex> indexes) throws SQLException {
        m.select("SELECT index_name,is_unique,unnest(expressions::VARCHAR[]),generate_subscripts(expressions::VARCHAR[],1) " +
            "FROM duckdb_indexes() WHERE database_name=? AND schema_name=? AND table_name=? ORDER BY index_name,4", row -> {
            String expression = row.getString(3);
            if (expression.startsWith("\"") && expression.endsWith("\""))
                expression = expression.substring(1,expression.length()-1).replace("\"\"","\"");
            m.addIndex(indexes,row.getString(1),row.getBoolean(2),expression);
            return true;
        },m.catalog,m.schema,m.req.table);
    }

    static String definition(Metadata m) throws SQLException {
        String kind = m.req.objectType;
        if (kind.equals("FUNCTION")) {
            String[] result = new String[1];
            m.select("""
                SELECT function_type, parameters, macro_definition FROM duckdb_functions()
                WHERE database_name=? AND schema_name=? AND function_name=? AND NOT internal
                  AND macro_definition IS NOT NULL AND (?='' OR parameters::VARCHAR=?)
                """, row -> {
                if (result[0] != null) throw new SQLException("宏有多个重载，请选择具体签名");
                List<String> params = new ArrayList<>();
                for (Object name : (Object[])row.getArray(2).getArray()) params.add(m.db.quote(name.toString()));
                result[0] = "CREATE OR REPLACE MACRO " + m.db.qualified(m.req) + "(" +
                    String.join(", ",params) + ") AS " + (row.getString(1).equals("table_macro") ? "TABLE " : "") +
                    row.getString(3) + ";";
                return true;
            },m.catalog,m.schema,m.req.table,m.req.specificName,m.req.specificName);
            return result[0];
        }
        String object = switch (kind) {
            case "INDEX" -> "index";
            case "SEQUENCE" -> "sequence";
            case "VIEW" -> "view";
            default -> "table";
        };
        String source = object.equals("index") ? "indexes" : object+"s";
        return m.scalar("SELECT sql FROM duckdb_"+source+"() WHERE database_name=? AND schema_name=? AND "+
            object+"_name=?",1,m.catalog,m.schema,m.req.table);
    }
}
