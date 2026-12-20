import java.lang.reflect.Constructor;
import java.lang.reflect.Method;
import java.sql.*;
import java.time.*;
import java.util.regex.Pattern;

final class GaussDB {
    private static final Pattern BITS = Pattern.compile("[01]*");

    private GaussDB() {}

    static boolean bind(PreparedStatement stmt, int i, String type, String value, boolean openGauss) throws SQLException {
        if (value == null) {
            // BIT and BOOL both appear as Types.BIT but have incompatible wire types.
            stmt.setNull(i,Types.NULL);
            return true;
        }
        switch (type) {
            case "BIT", "VARBIT", "BIT VARYING" -> {
                if (!BITS.matcher(value).matches()) throw new IllegalArgumentException();
                // Dolphin interprets an untyped BIT string as bytes (40 bits
                // for "00101"). Native VARBIT preserves leading zeroes even
                // in a BIT(1) assignment or an optimistic WHERE predicate.
                if (openGauss && type.equals("BIT")) stmt.setObject(i,OpenGaussBits.of(value));
                else stmt.setObject(i,value,Types.OTHER);
            }
            case "DATEA", "TIMESTAMP", "TIMESTAMP WITHOUT TIME ZONE" -> {
                // A-mode DATE includes time to the second. Its text output can
                // have an AD suffix, and parsing an arbitrary string would
                // depend on the session's NLS_DATE_FORMAT.
                boolean dateA = type.equals("DATEA");
                String iso = dateA && value.regionMatches(true,value.length()-3," AD",0,3)
                    ? value.substring(0,value.length()-3) : value;
                LocalDateTime date = iso.length()==10 ? LocalDate.parse(iso).atStartOfDay()
                    : LocalDateTime.parse(iso.replace(' ','T'));
                if (dateA && (date.getNano()!=0 || date.getYear()<=0)) throw new IllegalArgumentException();
                checkPrecision(date.getNano());
                stmt.setObject(i,date);
            }
            case "TIME", "TIME WITHOUT TIME ZONE" -> {
                LocalTime time = LocalTime.parse(value);
                checkPrecision(time.getNano());
                stmt.setObject(i,time);
            }
            case "TIMESTAMPTZ", "TIMESTAMP WITH TIME ZONE" -> {
                OffsetDateTime date = OffsetDateTime.parse(SqlText.normalizeOffset(value).replace(' ','T'));
                checkPrecision(date.getNano());
                checkOffset(date.getOffset());
                stmt.setObject(i,date);
            }
            case "TIMETZ", "TIME WITH TIME ZONE" -> {
                // Neither JDBC driver can infer OffsetTime. Validate it
                // first, then let the target column infer the native OID.
                String iso = SqlText.normalizeOffset(value);
                OffsetTime time = OffsetTime.parse(iso);
                checkPrecision(time.getNano());
                checkOffset(time.getOffset());
                stmt.setObject(i,iso,Types.OTHER);
            }
            default -> { return false; }
        }
        return true;
    }

    // Driver classes are available only at runtime. Resolve this fixed
    // native type once per openGauss worker, not for each imported row.
    private record OpenGaussBits(Constructor<?> constructor, Method setType, Method setValue) {
        private static final OpenGaussBits TYPE = load();

        private static OpenGaussBits load() {
            try {
                Class<?> type = Class.forName("org.opengauss.util.PGobject");
                return new OpenGaussBits(type.getConstructor(),type.getMethod("setType",String.class),
                    type.getMethod("setValue",String.class));
            } catch (ReflectiveOperationException unsupported) {
                return null;
            }
        }

        static Object of(String value) throws SQLException {
            if (TYPE == null)
                throw new SQLFeatureNotSupportedException("当前 openGauss 驱动不支持原生位串参数","0A000");
            try {
                Object bits = TYPE.constructor.newInstance();
                TYPE.setType.invoke(bits,"varbit");
                TYPE.setValue.invoke(bits,value);
                return bits;
            } catch (ReflectiveOperationException failure) {
                throw new SQLException("openGauss 位串参数设置失败","22018",failure);
            }
        }
    }

    // GaussDB rounds fractional seconds beyond six digits. Reject a lossy
    // bind rather than changing an import or an optimistic comparison.
    private static void checkPrecision(int nanos) {
        if (nanos%1000!=0) throw new IllegalArgumentException();
    }

    private static void checkOffset(ZoneOffset offset) {
        if (Math.abs(offset.getTotalSeconds()) >= 16*3600) throw new IllegalArgumentException();
    }
}
