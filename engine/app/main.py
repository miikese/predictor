from fastapi import FastAPI

from app.evaluation import evaluate
from app.models import predict
from app.schemas import EvaluationRequest, PredictionRequest

app = FastAPI(title="BetPredictor Engine", version="0.1.0")


@app.get("/health")
def health() -> dict[str, str]:
    return {"status": "ok"}


@app.get("/ready")
def ready() -> dict[str, str]:
    return {"status": "ready"}


@app.post("/predict")
def create_prediction(request: PredictionRequest) -> dict:
    return predict(request)


@app.post("/evaluate")
def evaluate_models(request: EvaluationRequest) -> dict:
    return evaluate(request)
