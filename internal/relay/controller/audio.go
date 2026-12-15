package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/yeying-community/router/common"
	"github.com/yeying-community/router/common/client"
	"github.com/yeying-community/router/common/config"
	"github.com/yeying-community/router/common/ctxkey"
	"github.com/yeying-community/router/common/logger"
	"github.com/yeying-community/router/internal/admin/model"
	adminmodel "github.com/yeying-community/router/internal/admin/model"
	"github.com/yeying-community/router/internal/relay/adaptor/openai"
	"github.com/yeying-community/router/internal/relay/billing"
	relaychannel "github.com/yeying-community/router/internal/relay/channel"
	"github.com/yeying-community/router/internal/relay/meta"
	relaymodel "github.com/yeying-community/router/internal/relay/model"
	"github.com/yeying-community/router/internal/relay/relaymode"
)

func RelayAudioHelper(c *gin.Context, relayMode int) *relaymodel.ErrorWithStatusCode {
	ctx := c.Request.Context()
	meta := meta.GetByContext(c)
	audioModel := "whisper-1"

	tokenId := c.GetString(ctxkey.TokenId)
	channelProtocol := c.GetInt(ctxkey.Channel)
	channelId := c.GetString(ctxkey.ChannelId)
	userId := c.GetString(ctxkey.Id)
	group := c.GetString(ctxkey.Group)
	tokenName := c.GetString(ctxkey.TokenName)

	var ttsRequest openai.TextToSpeechRequest
	if relayMode == relaymode.AudioSpeech {
		// Read JSON
		err := common.UnmarshalBodyReusable(c, &ttsRequest)
		// Check if JSON is valid
		if err != nil {
			return openai.ErrorWrapper(err, "invalid_json", http.StatusBadRequest)
		}
		audioModel = ttsRequest.Model
		// Check if text is too long 4096
		if len(ttsRequest.Input) > 4096 {
			return openai.ErrorWrapper(errors.New("input is too long (over 4096 characters)"), "text_too_long", http.StatusBadRequest)
		}
	}
	var err error

	billingRatio := adminmodel.GetRouteBillingRatio(group, audioModel, channelId)
	groupRatio := billingRatio.EffectiveRatio
	pricing, pricingErr := adminmodel.ResolveChannelModelPricing(channelProtocol, meta.ChannelModelConfigs, audioModel)
	if pricingErr != nil {
		if groupRatio == 0 {
			pricing = adminmodel.ResolvedModelPricing{
				Model:     audioModel,
				Type:      adminmodel.InferModelType(audioModel),
				PriceUnit: adminmodel.ProviderPriceUnitPer1MTokens,
				Currency:  adminmodel.ProviderPriceCurrencyUSD,
				Source:    "group_free",
			}
		} else {
			return openai.ErrorWrapper(pricingErr, "model_pricing_not_configured", http.StatusServiceUnavailable)
		}
	}
	pricing = adminmodel.ResolveAudioRequestPricing(pricing, relayMode == relaymode.AudioSpeech)
	var quota int64
	var preConsumedQuota int64
	var estimatedQuantity int
	var estimatedChargeAmount int64
	billingSnapshot := billing.BillingSnapshot{}
	switch relayMode {
	case relaymode.AudioSpeech:
		billingSnapshot, err = billing.ComputeAudioSpeechBillingSnapshot(len(ttsRequest.Input), pricing, groupRatio)
		if err != nil {
			return openai.ErrorWrapper(err, "calculate_audio_quota_failed", http.StatusInternalServerError)
		}
		billingSnapshot.SetBillingRatioBreakdown(billingRatio)
		annotateAudioBillingSnapshot(&billingSnapshot, pricing.Source, relayMode)
		if err := billing.ApplyEstimatedProcurementCostFloor(&billingSnapshot, channelId, audioModel); err != nil {
			return openai.ErrorWrapper(err, "calculate_audio_quota_failed", http.StatusInternalServerError)
		}
		preConsumedQuota = billingSnapshot.ChargeAmount
		quota = preConsumedQuota
		estimatedQuantity = int(billingSnapshot.InputQuantity + billingSnapshot.OutputQuantity)
		estimatedChargeAmount = preConsumedQuota
	default:
		billingSnapshot, err = billing.ComputeAudioTextBillingSnapshot(int(config.ReadPrechargeReserveTokens()), pricing, groupRatio)
		if err != nil {
			return openai.ErrorWrapper(err, "calculate_audio_quota_failed", http.StatusInternalServerError)
		}
		billingSnapshot.SetBillingRatioBreakdown(billingRatio)
		annotateAudioBillingSnapshot(&billingSnapshot, pricing.Source, relayMode)
		if err := billing.ApplyEstimatedProcurementCostFloor(&billingSnapshot, channelId, audioModel); err != nil {
			return openai.ErrorWrapper(err, "calculate_audio_quota_failed", http.StatusInternalServerError)
		}
		preConsumedQuota = billingSnapshot.ChargeAmount
		estimatedQuantity = int(billingSnapshot.InputQuantity + billingSnapshot.OutputQuantity)
		estimatedChargeAmount = preConsumedQuota
	}
	billingPlan, quotaErr := reserveRelayQuota(ctx, meta, preConsumedQuota)
	if quotaErr != nil {
		return quotaErr
	}
	groupQuotaSettled := false
	defer func() {
		if !groupQuotaSettled {
			releaseRelayBillingPlan(ctx, billingPlan)
		}
	}()
	if billingPlan.ChargeUserBalance() {
		userBalanceAmount, err := getAvailableUserBalanceForBilling(ctx, userId, group)
		if err != nil {
			return openai.ErrorWrapper(err, "get_user_balance_failed", http.StatusInternalServerError)
		}

		if userBalanceAmount-preConsumedQuota < 0 {
			return openai.ErrorWrapper(errors.New("user balance is not enough"), "insufficient_user_balance", http.StatusForbidden)
		}
		if userBalanceAmount > 100*preConsumedQuota {
			// in this case, we do not pre-consume quota
			// because the user has enough quota
			preConsumedQuota = 0
		}
		err = model.CacheDecreaseUserQuota(userId, preConsumedQuota)
		if err != nil {
			return openai.ErrorWrapper(err, "decrease_user_quota_failed", http.StatusInternalServerError)
		}
		err = model.CacheDecreaseUserQuotaForGroup(userId, group, preConsumedQuota)
		if err != nil {
			return openai.ErrorWrapper(err, "decrease_user_group_quota_failed", http.StatusInternalServerError)
		}
		if preConsumedQuota > 0 {
			if strings.TrimSpace(tokenId) != "" {
				err := model.PreConsumeTokenQuota(tokenId, preConsumedQuota)
				if err != nil {
					return openai.ErrorWrapper(err, "pre_consume_token_quota_failed", http.StatusForbidden)
				}
			}
		}
	} else if preConsumedQuota > 0 && strings.TrimSpace(tokenId) != "" && billingPlan.ChargeTokenQuota() {
		if err := model.PreConsumeTokenRemainQuota(tokenId, preConsumedQuota); err != nil {
			return openai.ErrorWrapper(err, "pre_consume_token_quota_failed", http.StatusForbidden)
		}
	}
	succeed := false
	defer func() {
		if succeed {
			return
		}
		if preConsumedQuota > 0 {
			billing.ReturnPreConsumedQuota(c.Request.Context(), preConsumedQuota, tokenId, userId, group, billingPlan.ChargeUserBalance() && billingPlan.ChargeTokenQuota())
		}
	}()

	// map model name
	modelMapping := c.GetStringMapString(ctxkey.ModelMapping)
	if modelMapping != nil && modelMapping[audioModel] != "" {
		audioModel = modelMapping[audioModel]
	}

	baseURL := relaychannel.ChannelBaseURLs[channelProtocol]
	requestURL := c.Request.URL.String()
	if c.GetString(ctxkey.BaseURL) != "" {
		baseURL = c.GetString(ctxkey.BaseURL)
	}

	fullRequestURL := openai.GetFullRequestURL(baseURL, requestURL, channelProtocol)
	if channelProtocol == relaychannel.Azure {
		apiVersion := meta.Config.APIVersion
		if relayMode == relaymode.AudioTranscription {
			fullRequestURL = fmt.Sprintf("%s/openai/deployments/%s/audio/transcriptions?api-version=%s", baseURL, audioModel, apiVersion)
		} else if relayMode == relaymode.AudioSpeech {
			fullRequestURL = fmt.Sprintf("%s/openai/deployments/%s/audio/speech?api-version=%s", baseURL, audioModel, apiVersion)
		}
	}

	requestBody := &bytes.Buffer{}
	_, err = io.Copy(requestBody, c.Request.Body)
	if err != nil {
		return openai.ErrorWrapper(err, "new_request_body_failed", http.StatusInternalServerError)
	}
	c.Request.Body = io.NopCloser(bytes.NewBuffer(requestBody.Bytes()))
	responseFormat := c.DefaultPostForm("response_format", "json")

	req, err := http.NewRequest(c.Request.Method, fullRequestURL, requestBody)
	if err != nil {
		return openai.ErrorWrapper(err, "new_request_failed", http.StatusInternalServerError)
	}

	if (relayMode == relaymode.AudioTranscription || relayMode == relaymode.AudioSpeech) && channelProtocol == relaychannel.Azure {
		apiKey := c.Request.Header.Get("Authorization")
		apiKey = strings.TrimPrefix(apiKey, "Bearer ")
		req.Header.Set("api-key", apiKey)
		req.ContentLength = c.Request.ContentLength
	} else {
		req.Header.Set("Authorization", c.Request.Header.Get("Authorization"))
	}
	req.Header.Set("Content-Type", c.Request.Header.Get("Content-Type"))
	req.Header.Set("Accept", c.Request.Header.Get("Accept"))

	resp, err := client.HTTPClient.Do(req)
	if err != nil {
		return openai.ErrorWrapper(err, "do_request_failed", http.StatusInternalServerError)
	}

	err = req.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "close_request_body_failed", http.StatusInternalServerError)
	}
	err = c.Request.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "close_request_body_failed", http.StatusInternalServerError)
	}

	if relayMode != relaymode.AudioSpeech {
		responseBody, err := io.ReadAll(resp.Body)
		if err != nil {
			return openai.ErrorWrapper(err, "read_response_body_failed", http.StatusInternalServerError)
		}
		err = resp.Body.Close()
		if err != nil {
			return openai.ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
		}

		var openAIErr openai.SlimTextResponse
		if err = json.Unmarshal(responseBody, &openAIErr); err == nil {
			if openAIErr.Error.Message != "" {
				return openai.ErrorWrapper(fmt.Errorf("type %s, code %v, message %s", openAIErr.Error.Type, openAIErr.Error.Code, openAIErr.Error.Message), "request_error", http.StatusInternalServerError)
			}
		}

		var text string
		switch responseFormat {
		case "json":
			text, err = getTextFromJSON(responseBody)
		case "text":
			text, err = getTextFromText(responseBody)
		case "srt":
			text, err = getTextFromSRT(responseBody)
		case "verbose_json":
			text, err = getTextFromVerboseJSON(responseBody)
		case "vtt":
			text, err = getTextFromVTT(responseBody)
		default:
			return openai.ErrorWrapper(errors.New("unexpected_response_format"), "unexpected_response_format", http.StatusInternalServerError)
		}
		if err != nil {
			return openai.ErrorWrapper(err, "get_text_from_body_err", http.StatusInternalServerError)
		}
		textTokens := openai.CountTokenText(text, audioModel)
		billingSnapshot, err = billing.ComputeAudioTextBillingSnapshot(textTokens, pricing, groupRatio)
		if err != nil {
			return openai.ErrorWrapper(err, "calculate_audio_quota_failed", http.StatusInternalServerError)
		}
		billingSnapshot.SetBillingRatioBreakdown(billingRatio)
		annotateAudioBillingSnapshot(&billingSnapshot, pricing.Source, relayMode)
		if err := billing.ApplyEstimatedProcurementCostFloor(&billingSnapshot, channelId, audioModel); err != nil {
			logger.Errorf(ctx, "audio billing procurement cost estimate failed user_id=%s group=%s channel_id=%s model=%s err=%q", strings.TrimSpace(userId), strings.TrimSpace(group), strings.TrimSpace(channelId), strings.TrimSpace(audioModel), err.Error())
		}
		quota = billingSnapshot.ChargeAmount
		resp.Body = io.NopCloser(bytes.NewBuffer(responseBody))
	}
	if resp.StatusCode != http.StatusOK {
		return RelayErrorHandler(meta, resp)
	}
	succeed = true
	quotaDelta := quota - preConsumedQuota
	billingSnapshot.ChargeAmount = quota
	billingSnapshot.SetBillingRatioBreakdown(billingRatio)
	defer func(ctx context.Context) {
		billing.PostConsumeQuota(
			ctx,
			tokenId,
			quotaDelta,
			quota,
			userId,
			group,
			channelId,
			pricing,
			groupRatio,
			audioModel,
			tokenName,
			billingPlan.ChargeUserBalance(),
			billingPlan.ChargeTokenQuota(),
			billingPlan.PackageReservation,
			billingSnapshot,
			func(entry *model.Log) {
				applyRouteObservabilityToLog(entry, meta, audioModel)
				annotateAudioPreConsumeLogFields(entry, estimatedQuantity, estimatedChargeAmount)
			},
		)
		if billingPlan.UsesRequestPackage() {
			settleRelayBillingPlan(ctx, billingPlan, quota)
		}
	}(context.WithoutCancel(c.Request.Context()))
	groupQuotaSettled = true

	for k, v := range resp.Header {
		c.Writer.Header().Set(k, v[0])
	}
	c.Writer.WriteHeader(resp.StatusCode)

	_, err = io.Copy(c.Writer, resp.Body)
	if err != nil {
		return openai.ErrorWrapper(err, "copy_response_body_failed", http.StatusInternalServerError)
	}
	err = resp.Body.Close()
	if err != nil {
		return openai.ErrorWrapper(err, "close_response_body_failed", http.StatusInternalServerError)
	}
	return nil
}

func getTextFromVTT(body []byte) (string, error) {
	return getTextFromSRT(body)
}

func getTextFromVerboseJSON(body []byte) (string, error) {
	var whisperResponse openai.WhisperVerboseJSONResponse
	if err := json.Unmarshal(body, &whisperResponse); err != nil {
		return "", fmt.Errorf("unmarshal_response_body_failed err :%w", err)
	}
	return whisperResponse.Text, nil
}

func getTextFromSRT(body []byte) (string, error) {
	scanner := bufio.NewScanner(strings.NewReader(string(body)))
	var builder strings.Builder
	var textLine bool
	for scanner.Scan() {
		line := scanner.Text()
		if textLine {
			builder.WriteString(line)
			textLine = false
			continue
		} else if strings.Contains(line, "-->") {
			textLine = true
			continue
		}
	}
	if err := scanner.Err(); err != nil {
		return "", err
	}
	return builder.String(), nil
}

func getTextFromText(body []byte) (string, error) {
	return strings.TrimSuffix(string(body), "\n"), nil
}

func getTextFromJSON(body []byte) (string, error) {
	var whisperResponse openai.WhisperJSONResponse
	if err := json.Unmarshal(body, &whisperResponse); err != nil {
		return "", fmt.Errorf("unmarshal_response_body_failed err :%w", err)
	}
	return whisperResponse.Text, nil
}
