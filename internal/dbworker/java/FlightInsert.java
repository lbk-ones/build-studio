import java.math.*;
import java.nio.charset.StandardCharsets;
import java.sql.*;
import java.time.*;
import java.util.*;

// Doris Flight SQL reports no JDBC bind slots and HiveServer2 does not
// implement JDBC executeBatch. For the panel's fixed INSERT
// template only, parse the entire grammar and render one multi-row statement.
// Text and binary values become hex digits, never SQL text. This adapter is
// selected before execution and never retries a potentially successful write.
final class FlightInsert {
    private static final char QUOTE = 96;
    private final String input;
    private int at;

    private FlightInsert(String template) { input = template; }

    static String build(String template, Request req, boolean hive) throws SQLException {
        if (hive && template.contains("${")) throw invalid();
        FlightInsert parser = new FlightInsert(template);
        parser.keyword("INSERT");
        parser.keyword("INTO");
        StringBuilder sql = new StringBuilder("INSERT INTO ").append(parser.identifier());
        if (parser.accept('.')) sql.append('.').append(parser.identifier());
        if (!hive && parser.accept('.')) sql.append('.').append(parser.identifier());
        parser.expect('(');
        sql.append(" (");
        int count = 0;
        do {
            if (count != 0) sql.append(',');
            sql.append(parser.identifier());
            if (++count > Wire.MAX_COLUMNS) throw invalid();
        } while (parser.accept(','));
        parser.expect(')');
        parser.keyword("VALUES");
        parser.expect('(');
        for (int i=0; i<count; i++) {
            if (i != 0) parser.expect(',');
            parser.expect('?');
        }
        parser.expect(')');
        parser.space();
        if (parser.at != template.length()) throw invalid();
        if (req.types.length != 0 && req.types.length != count) throw invalid();
        sql.append(") VALUES ");
        for (int row=0;row<req.batch.length;row++) {
            if (req.batch[row].length != count) throw invalid();
            if (row != 0) sql.append(',');
            sql.append('(');
            for (int col=0;col<count;col++) {
                if (col != 0) sql.append(',');
                String type = req.types.length == 0 ? "" : req.types[col];
                try { sql.append(expression(type,req.batch[row][col],hive)); }
                catch (IllegalArgumentException | DateTimeException bad) {
                    throw new SQLException("第 " + (row+1) + " 行第 " + (col+1) + " 列的参数类型不匹配","22018");
                }
            }
            sql.append(')');
        }
        return sql.toString();
    }

    private static String expression(String type, String value, boolean hive) {
        if (value == null) return "NULL";
        if (hive && (type.startsWith("MAP<") || type.startsWith("ARRAY<") || type.startsWith("STRUCT<")
                || type.startsWith("UNIONTYPE<"))) throw new IllegalArgumentException();
        switch (type) {
            case "INT","INTEGER","BIGINT","LARGEINT","TINYINT","SMALLINT":
                if (value.length() > 128) throw new IllegalArgumentException();
                return new BigInteger(value).toString();
            case "DECIMAL","DECIMALV2","DECIMALV3","NUMERIC","FLOAT","DOUBLE": {
                if (value.length() > 128) throw new IllegalArgumentException();
                BigDecimal decimal = new BigDecimal(value);
                if (decimal.scale() < -512 || decimal.scale() > 512) throw new IllegalArgumentException();
                if (hive && (type.equals("DECIMAL") || type.equals("NUMERIC"))) {
                    if (decimal.scale()>38 || decimal.precision()-decimal.scale()>38)
                        throw new IllegalArgumentException();
                    return decimal.toPlainString()+"BD";
                }
                return decimal.toPlainString();
            }
            case "BOOLEAN","BOOL","BIT":
                return switch (value.toLowerCase(Locale.ROOT)) {
                    case "1","true","yes","t" -> "TRUE";
                    case "0","false","no","f" -> "FALSE";
                    default -> throw new IllegalArgumentException();
                };
            case "BINARY","VARBINARY","BLOB":
                if (!value.startsWith("0x") && !value.startsWith("0X")) throw new IllegalArgumentException();
                return hex(HexFormat.of().parseHex(value.substring(2)));
            case "DATE","DATEV2": {
                LocalDate date = LocalDate.parse(value);
                if (hive) return "DATE '" + date + "'";
                break;
            }
            case "DATETIME","DATETIMEV2","TIMESTAMP": {
                LocalDateTime ts = LocalDateTime.parse(value.replace(' ','T'));
                if (hive) return "TIMESTAMP '" + java.time.format.DateTimeFormatter.ISO_LOCAL_DATE_TIME
                    .format(ts).replace('T',' ') + "'";
                break;
            }
        }
        String encoded = hex(value.getBytes(StandardCharsets.UTF_8));
        return hive ? "CAST(" + encoded + " AS STRING)" : encoded;
    }

    private static String hex(byte[] data) { return "UNHEX('" + HexFormat.of().formatHex(data) + "')"; }

    private static SQLException invalid() {
        return new SQLException("Doris Flight SQL 和 Hive 批处理仅支持面板生成的带引号表名和列名的 INSERT INTO … VALUES (?, …) 模板");
    }

    private void space() {
        while (at < input.length() && Character.isWhitespace(input.charAt(at))) at++;
    }

    private boolean accept(char c) {
        space();
        if (at == input.length() || input.charAt(at) != c) return false;
        at++;
        return true;
    }

    private void expect(char c) throws SQLException {
        if (!accept(c)) throw invalid();
    }

    private void keyword(String word) throws SQLException {
        space();
        if (!input.regionMatches(true,at,word,0,word.length())) throw invalid();
        at += word.length();
        if (at == input.length() || !Character.isWhitespace(input.charAt(at))) throw invalid();
    }

    private String identifier() throws SQLException {
        space();
        int start = at;
        expect(QUOTE);
        while (at < input.length()) {
            char c = input.charAt(at++);
            if (c == '\\' || Character.isISOControl(c)) throw invalid();
            if (c != QUOTE) continue;
            if (at < input.length() && input.charAt(at) == QUOTE) { at++; continue; }
            if (at-start <= 2 || at-start > 1026) throw invalid();
            return input.substring(start,at);
        }
        throw invalid();
    }
}
