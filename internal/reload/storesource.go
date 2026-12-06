package reload

import (
	"context"

	"github.com/EquentR/delens/internal/snapshot"
	"github.com/EquentR/delens/internal/store"
)

// storeSource 把 store.ConfigStore 适配为 Source。
// 这是该适配的唯一实现点——此前 main 与各集成测试各自复制同一个适配器（阶段 5d 归并）。
type storeSource struct{ cs *store.ConfigStore }

// NewStoreSource 返回以 store.ConfigStore 为配置来源的 Source。
func NewStoreSource(cs *store.ConfigStore) Source {
	return storeSource{cs: cs}
}

func (s storeSource) Load(ctx context.Context) (Loaded, error) {
	st, err := s.cs.Load(ctx)
	if err != nil {
		return Loaded{}, err
	}
	var sampleRate float64
	if st.Config.BlindSampleRate != nil {
		sampleRate = *st.Config.BlindSampleRate
	}
	groups := make([]snapshot.PolicyGroup, len(st.Config.PolicyGroups))
	for i, g := range st.Config.PolicyGroups {
		groups[i] = snapshot.PolicyGroup{
			ID:              g.ID,
			Name:            g.Name,
			InjectionMode:   g.InjectionMode,
			CategoryCodes:   g.CategoryCodes,
			BlindSampleRate: g.BlindSampleRate,
		}
	}
	return Loaded{
		Version: st.Version,
		Input: snapshot.Input{
			Rules:                   st.Config.Rules,
			Categories:              st.Config.Categories,
			Profiles:                st.Config.Profiles,
			PolicyGroups:            groups,
			InjectionMode:           st.Config.InjectionMode,
			BlindSampleRate:         sampleRate,
			CaptureTriggeredPayload: st.Config.CaptureTriggeredPayload,
		},
		Warnings: st.Warnings,
	}, nil
}
