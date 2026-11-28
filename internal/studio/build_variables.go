package studio

import (
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"strconv"
	"sync/atomic"
	"time"
)

// buildVariables 保存需要在预览和正式提交之间复用的动态变量。
type buildVariables struct {
	date, uuid, snowKey, executionID string
}

// newBuildVariables 为一次预览生成构建时间、随机 UUID、雪花键和随机执行 ID。
// 这些值也会放入计划确认串，使提交阶段可以复用。
func newBuildVariables(now time.Time) buildVariables {
	var value [16]byte
	rand.Read(value[:])
	value[6] = (value[6] & 0x0f) | 0x40
	value[8] = (value[8] & 0x3f) | 0x80
	return buildVariables{
		date:        now.Format(currentDateLayout),
		uuid:        fmt.Sprintf("%x-%x-%x-%x-%x", value[:4], value[4:6], value[6:8], value[8:10], value[10:]),
		snowKey:     strconv.FormatInt(nextSnowflake(now), 10),
		executionID: id(),
	}
}

const snowflakeEpoch = 1704067200000 // 2024-01-01 UTC in milliseconds.

var snowflakeState atomic.Int64
var snowflakeWorker = func() int64 {
	var bytes [2]byte
	rand.Read(bytes[:])
	return int64(binary.BigEndian.Uint16(bytes[:]) & 0x3ff)
}()

// nextSnowflake 使用毫秒时间、进程内随机节点标识和序列号生成雪花键。
// 通过原子比较并交换推进时间与序列状态，处理并发请求及本机时钟回拨。
func nextSnowflake(now time.Time) int64 {
	base := max(0, now.UnixMilli()-snowflakeEpoch) << 12
	for {
		last := snowflakeState.Load()
		next := max(base, last+1)
		if snowflakeState.CompareAndSwap(last, next) {
			return ((next >> 12) << 22) | (snowflakeWorker << 12) | (next & 0xfff)
		}
	}
}
