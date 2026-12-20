import java.sql.SQLException;

// Offline H2 aliases. These stand in for server functions only. They never
// connect to a vendor process, load a vendor jar, or execute a DDL string.
public final class CatalogFunctions {
    private static int calls;

    public static int calls() { return calls; }

    public static String view(int oid) throws SQLException {
        return switch (oid) {
            case 11 -> "SELECT 'public' AS label;";
            case 12 -> "SELECT 'other' AS label;";
            case 13 -> "CREATE OR REPLACE VIEW PUBLIC.DEFINED AS SELECT 1 AS id;";
            case 14 -> "SELECT 'cached' AS label";
            default -> throw new SQLException("fixture view inaccessible");
        };
    }

    public static String ddl(String type, String name, String schema) throws SQLException {
        calls++;
        if (!"TABLE".equals(type) || !"PUBLIC".equals(schema))
            throw new SQLException("wrong type or owner");
        return switch (name) {
            case "OK" -> "CREATE TABLE PUBLIC.OK(id INTEGER, label VARCHAR(32))";
            case "Q\" A" -> "CREATE TABLE \"PUBLIC\".\"Q\"\" A\"(id INTEGER)";
            case "WRONG_OWNER" -> "CREATE TABLE OTHER.WRONG_OWNER(id INTEGER)";
            case "WRONG_NAME" -> "CREATE TABLE PUBLIC.OTHER(id INTEGER)";
            default -> throw new SQLException("fixture extension error");
        };
    }
}
